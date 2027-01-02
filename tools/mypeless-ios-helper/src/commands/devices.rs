use super::doctor::endpoint;
use crate::error::{Code, Error, Result};
use idevice::{
    IdeviceService,
    installation_proxy::InstallationProxyClient,
    lockdown::LockdownClient,
    provider::{IdeviceProvider, UsbmuxdProvider},
    usbmuxd::{Connection, UsbmuxdAddr, UsbmuxdDevice},
};
use plist::{Dictionary, Value};
use serde::{Deserialize, Serialize};
use serde_json::json;
use std::{collections::BTreeMap, time::Duration};

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Params {
    #[serde(default)]
    bundle_ids: Vec<String>,
    #[serde(default)]
    include_network: bool,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Lookup {
    udid: String,
    bundle_ids: Vec<String>,
}

fn dedup(devices: Vec<UsbmuxdDevice>, network: bool) -> BTreeMap<String, UsbmuxdDevice> {
    let mut found = BTreeMap::new();
    for device in devices {
        match device.connection_type {
            Connection::Usb => {
                found.insert(device.udid.to_ascii_lowercase(), device);
            }
            Connection::Network(_) if network => {
                found
                    .entry(device.udid.to_ascii_lowercase())
                    .or_insert(device);
            }
            _ => (),
        }
    }
    found
}

async fn list(network: bool) -> Result<BTreeMap<String, UsbmuxdDevice>> {
    let mut mux = UsbmuxdAddr::default()
        .connect(1)
        .await
        .map_err(|_| Code::Mux)?;
    Ok(dedup(mux.get_devices().await?, network))
}

pub async fn find(udid: &str) -> Result<UsbmuxdDevice> {
    if udid.is_empty() {
        return Err(Code::Invalid.into());
    }
    list(true)
        .await?
        .remove(&udid.to_ascii_lowercase())
        .ok_or_else(|| Code::Offline.into())
}

pub fn transport(device: &UsbmuxdDevice) -> &'static str {
    match device.connection_type {
        Connection::Usb => "usb",
        _ => "network",
    }
}

pub fn provider(device: &UsbmuxdDevice) -> UsbmuxdProvider {
    device.to_provider(UsbmuxdAddr::default(), "Mypeless")
}

pub fn string(dict: &Dictionary, key: &str) -> String {
    dict.get(key)
        .and_then(Value::as_string)
        .unwrap_or_default()
        .to_owned()
}

#[derive(Serialize, Debug, PartialEq, Eq)]
pub struct App {
    pub version: String,
    pub build: u64,
}

pub fn app(dict: &Dictionary) -> Option<App> {
    let version = string(dict, "CFBundleShortVersionString");
    let build = dict.get("CFBundleVersion")?;
    let build = build
        .as_unsigned_integer()
        .or_else(|| build.as_string()?.parse().ok())?;
    (!version.is_empty()).then_some(App { version, build })
}

pub async fn apps(provider: &UsbmuxdProvider, ids: Vec<String>) -> Result<BTreeMap<String, App>> {
    if ids.is_empty() {
        return Ok(BTreeMap::new());
    }
    let mut proxy = InstallationProxyClient::connect(provider).await?;
    let mut result = proxy.get_apps(Some("User"), Some(ids.clone())).await?;
    Ok(ids
        .into_iter()
        .filter_map(|id| {
            let app = app(result.remove(&id)?.as_dictionary()?)?;
            Some((id, app))
        })
        .collect())
}

async fn start_session(provider: &UsbmuxdProvider, lockdown: &mut LockdownClient) -> Result<()> {
    let pairing = provider.get_pairing_file().await.map_err(|error| {
        let mapped = Error::from(error);
        if mapped.code == Code::Internal.wire() {
            Code::Unpaired.into()
        } else {
            mapped
        }
    })?;
    lockdown.start_session(&pairing).await?;
    Ok(())
}

async fn describe(device: UsbmuxdDevice, bundle_ids: Vec<String>) -> Option<serde_json::Value> {
    let provider = provider(&device);
    let mut values = Dictionary::new();
    let mut lockdown = match LockdownClient::connect(&provider).await {
        Ok(client) => client,
        Err(error) => {
            return Some(device_row(
                &device,
                &values,
                false,
                Error::from(error).code,
                BTreeMap::new(),
            ));
        }
    };
    if let Ok(Value::Dictionary(raw)) = lockdown.get_value(None, None).await {
        values = raw;
    }
    let session = start_session(&provider, &mut lockdown).await;
    if session.is_ok()
        && let Ok(Value::Dictionary(raw)) = lockdown.get_value(None, None).await
    {
        values.extend(raw);
    }
    let class = string(&values, "DeviceClass");
    let product = string(&values, "ProductType");
    let is_ios = matches!(class.as_str(), "iPhone" | "iPad")
        || product.starts_with("iPhone")
        || product.starts_with("iPad");
    if !is_ios && (!class.is_empty() || !product.is_empty() || session.is_ok()) {
        return None;
    }
    let installed = if session.is_ok() {
        apps(&provider, bundle_ids).await.unwrap_or_default()
    } else {
        BTreeMap::new()
    };
    Some(device_row(
        &device,
        &values,
        session.is_ok(),
        session.err().map_or("", |error| error.code),
        installed,
    ))
}

fn device_row(
    device: &UsbmuxdDevice,
    values: &Dictionary,
    paired: bool,
    error: &str,
    installed: BTreeMap<String, App>,
) -> serde_json::Value {
    json!({"udid": device.udid, "name": string(values, "DeviceName"), "osVersion": string(values, "ProductVersion"),
        "deviceClass": string(values, "DeviceClass"), "productType": string(values, "ProductType"),
        "transport": transport(device), "deviceId": device.device_id, "networkAddress": match device.connection_type { Connection::Network(address) => address.to_string(), _ => String::new() },
        "paired": paired, "errorCode": error, "installedApps": installed})
}

pub async fn run(params: Params) -> Result {
    let mut tasks = tokio::task::JoinSet::new();
    for device in list(params.include_network).await?.into_values() {
        let bundle_ids = params.bundle_ids.clone();
        tasks.spawn(async move {
            match tokio::time::timeout(Duration::from_secs(5), describe(device.clone(), bundle_ids))
                .await
            {
                Ok(row) => row,
                Err(_) => Some(device_row(
                    &device,
                    &Dictionary::new(),
                    false,
                    Code::Internal.wire(),
                    BTreeMap::new(),
                )),
            }
        });
    }
    let mut rows = Vec::new();
    while let Some(result) = tasks.join_next().await {
        if let Ok(Some(row)) = result {
            rows.push(row);
        }
    }
    rows.sort_by(|left, right| left["udid"].as_str().cmp(&right["udid"].as_str()));
    Ok(json!({"usbmuxdEndpoint": endpoint(), "devices": rows}))
}

pub async fn trusted_provider(device: &UsbmuxdDevice) -> Result<UsbmuxdProvider> {
    let provider = provider(device);
    let mut lockdown = LockdownClient::connect(&provider).await?;
    start_session(&provider, &mut lockdown).await?;
    Ok(provider)
}

pub async fn lookup(params: Lookup) -> Result {
    let device = find(&params.udid).await?;
    let provider = trusted_provider(&device).await?;
    let installed = apps(&provider, params.bundle_ids).await?;
    Ok(json!({"udid": device.udid, "transport": transport(&device), "apps": installed}))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn usb_wins_regardless_of_enumeration_order() {
        let usb = UsbmuxdDevice {
            connection_type: Connection::Usb,
            udid: "PHONE".into(),
            device_id: 1,
        };
        let wifi = UsbmuxdDevice {
            connection_type: Connection::Network("127.0.0.2".parse().unwrap()),
            udid: "phone".into(),
            device_id: 2,
        };
        assert_eq!(
            dedup(vec![usb.clone(), wifi.clone()], true)["phone"].device_id,
            1
        );
        assert_eq!(dedup(vec![wifi.clone(), usb], true)["phone"].device_id, 1);
        assert!(dedup(vec![wifi], false).is_empty());
    }
}
