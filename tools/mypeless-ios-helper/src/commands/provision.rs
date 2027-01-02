use super::auth;
use crate::{
    error::{Code, Error, Result},
    protocol::Output,
    storage::InMemoryStorage,
};
use base64::prelude::*;
use isideload::{
    auth::apple_account::AppToken,
    dev::developer_session::{
        AppIdsApi, CertificatesApi, DeveloperDeviceType::Ios, DeveloperSession, DeveloperTeam,
        DevelopmentCertificate, DevicesApi,
    },
    util::storage::SideloadingStorage,
};
use rsa::{
    RsaPrivateKey,
    pkcs1::EncodeRsaPublicKey,
    pkcs8::{DecodePrivateKey, EncodePrivateKey, LineEnding},
};
use serde::Deserialize;
use serde_json::{Map, Value, json};
use sha1::{Digest, Sha1};
use std::time::{SystemTime, UNIX_EPOCH};
use time::{OffsetDateTime, format_description::well_known::Rfc3339};
use x509_cert::{Certificate, der::Decode};
use zeroize::Zeroizing;

const MACHINE: &str = "Mypeless";

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Params {
    email: String,
    team_id: String,
    machine_name: String,
    anisette_urls: Vec<String>,
    #[serde(default)]
    anisette_state_base64: Zeroizing<String>,
    session: Session,
    device: Device,
    components: Vec<Component>,
    #[serde(default)]
    private_key_pkcs8_base64: Zeroizing<String>,
    #[serde(default)]
    allow_revoke_cert: bool,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Session {
    adsid: String,
    app_token: AppToken,
}

#[derive(Deserialize)]
struct Device {
    udid: String,
    name: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Component {
    name: String,
    bundle_id: String,
    app_name: String,
}

fn key(email: &str, encoded: &str, storage: &InMemoryStorage) -> Result<(String, RsaPrivateKey)> {
    let name = InMemoryStorage::key(email);
    if !encoded.is_empty() {
        storage.store(&name, encoded)?;
    }
    let private_key = if let Some(data) = storage.export(&name) {
        let data = Zeroizing::new(data);
        let der = Zeroizing::new(
            BASE64_STANDARD
                .decode(data.as_bytes())
                .map_err(|_| Code::Invalid)?,
        );
        RsaPrivateKey::from_pkcs8_der(&der).map_err(|_| Code::Invalid)?
    } else {
        let key = RsaPrivateKey::new(&mut rand::thread_rng(), 2048).map_err(|_| Code::Internal)?;
        storage.store_data(
            &name,
            key.to_pkcs8_der().map_err(|_| Code::Internal)?.as_bytes(),
        )?;
        key
    };
    Ok((name, private_key))
}

fn usable(cert: &DevelopmentCertificate, public_key: &[u8]) -> Option<(Vec<u8>, Certificate)> {
    let der = cert.cert_content.as_ref()?.as_ref();
    let cert = Certificate::from_der(der).ok()?;
    let body = &cert.tbs_certificate;
    let now = SystemTime::now();
    (body.validity.not_before.to_system_time() <= now
        && body.validity.not_after.to_system_time() > now
        && body.subject_public_key_info.subject_public_key.as_bytes()? == public_key)
        .then(|| (der.to_vec(), cert))
}

fn csr(key: &RsaPrivateKey) -> Result<String> {
    let pem = key
        .to_pkcs8_pem(LineEnding::LF)
        .map_err(|_| Code::Internal)?;
    let key_pair = rcgen::KeyPair::from_pkcs8_pem_and_sign_algo(&pem, &rcgen::PKCS_RSA_SHA256)
        .map_err(|_| Code::Internal)?;
    let mut params = rcgen::CertificateParams::default();
    params
        .distinguished_name
        .push(rcgen::DnType::CommonName, MACHINE);
    params
        .serialize_request(&key_pair)
        .and_then(|request| request.pem())
        .map_err(|_| Code::Internal.into())
}

async fn certificate(
    session: &mut DeveloperSession,
    team: &DeveloperTeam,
    key: &RsaPrivateKey,
    allow_revoke: bool,
) -> Result<(Vec<u8>, Certificate, bool)> {
    let public_key = key
        .to_public_key()
        .to_pkcs1_der()
        .map_err(|_| Code::Internal)?;
    let existing = session.list_ios_certs(team).await?;
    if let Some((der, cert)) = existing
        .iter()
        .filter(|cert| cert.machine_name.as_deref() == Some(MACHINE))
        .find_map(|cert| usable(cert, public_key.as_bytes()))
    {
        return Ok((der, cert, false));
    }
    let request = csr(key)?;
    let issued = match session
        .submit_development_csr(team, request.clone(), MACHINE.into(), None)
        .await
    {
        Ok(issued) => issued,
        Err(report) => {
            let mut error = Error::from(report);
            if error.code != Code::CertLimit.wire() {
                return Err(error);
            }
            error.details.insert("existingCerts".into(), Value::Array(existing.iter().map(|cert| json!({
                "serialNumber": cert.serial_number, "machineName": cert.machine_name,
                "expiresAt": cert.expiration_date.map(|date| date.to_xml_format()),
            })).collect()));
            let candidate = existing
                .iter()
                .filter(|cert| cert.machine_name.as_deref() == Some(MACHINE))
                .filter_map(|cert| Some((cert.expiration_date?, cert.serial_number.as_deref()?)))
                .min_by_key(|(expiry, _)| SystemTime::from(*expiry));
            let Some((_, serial)) = candidate.filter(|_| allow_revoke) else {
                return Err(error);
            };
            session.revoke_development_cert(team, serial, Ios).await?;
            session
                .submit_development_csr(team, request, MACHINE.into(), None)
                .await?
        }
    };
    let (der, cert) = session
        .list_ios_certs(team)
        .await?
        .iter()
        .find(|cert| cert.certificate_id.as_ref() == Some(&issued.cert_request_id))
        .and_then(|cert| usable(cert, public_key.as_bytes()))
        .ok_or(Code::Internal)?;
    Ok((der, cert, true))
}

pub async fn run(
    params: Params,
    output: &Output,
    storage: &InMemoryStorage,
    rate: tokio::sync::watch::Sender<u16>,
) -> Result {
    storage.import_state(&params.anisette_state_base64)?;
    let [host, keyboard] = ["host", "keyboard"].map(|name| {
        params
            .components
            .iter()
            .find(|component| component.name == name)
    });
    if params.machine_name != MACHINE
        || params.team_id.len() != 10
        || !params
            .team_id
            .bytes()
            .all(|byte| byte.is_ascii_uppercase() || byte.is_ascii_digit())
        || params.device.udid.is_empty()
        || params.device.name.is_empty()
        || params.components.len() != 2
        || !matches!((host, keyboard), (Some(host), Some(keyboard)) if keyboard.bundle_id == format!("{}.keyboard", host.bundle_id))
        || params.components.iter().any(|component| {
            component.app_name.is_empty()
                || component.bundle_id.is_empty()
                || !component
                    .bundle_id
                    .bytes()
                    .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'-'))
        })
    {
        return Err(Code::Invalid.into());
    }
    if params.session.app_token.token.is_empty()
        || params.session.adsid.is_empty()
        || u128::from(params.session.app_token.expiry)
            <= SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .map_err(|_| Code::Internal)?
                .as_millis()
    {
        return Err(Code::Session.into());
    }
    let (account, url) = auth::prepare(&params.email, params.anisette_urls, storage, rate).await?;
    let mut session = DeveloperSession::new(
        params.session.app_token,
        params.session.adsid,
        account.grandslam_client,
        account.anisette_generator,
    );
    let team = DeveloperTeam {
        name: None,
        team_id: params.team_id,
        r#type: None,
        status: None,
    };
    output.progress("registering_device", 10);
    session
        .ensure_device_registered(&team, &params.device.name, &params.device.udid, Ios)
        .await?;
    output.progress("registering_app_ids", 25);
    let existing = session.list_app_ids(&team, Ios).await?.app_ids;
    let mut app_ids = Vec::new();
    for component in &params.components {
        let app = match existing
            .iter()
            .find(|app| app.identifier == component.bundle_id)
        {
            Some(app) => app.clone(),
            None => {
                session
                    .add_app_id(&team, &component.app_name, &component.bundle_id, Ios)
                    .await?
            }
        };
        app_ids.push(app);
    }
    output.progress("provisioning_certificate", 50);
    let (key_name, private_key) = key(&params.email, &params.private_key_pkcs8_base64, storage)?;
    let (der, cert, generated) =
        certificate(&mut session, &team, &private_key, params.allow_revoke_cert).await?;
    drop(private_key);
    output.progress("downloading_profiles", 75);
    let mut profiles = Map::new();
    for (component, app) in params.components.iter().zip(app_ids) {
        let profile = session
            .download_team_provisioning_profile(&team, &app, Ios)
            .await?;
        profiles.insert(component.name.clone(), json!({"uuid": profile.uuid, "bundleId": component.bundle_id,
            "expiresAt": profile.date_expire.to_xml_format(), "cmsBase64": BASE64_STANDARD.encode(profile.encoded_profile.as_ref())}));
    }
    let body = cert.tbs_certificate;
    let not_after = OffsetDateTime::from(body.validity.not_after.to_system_time())
        .format(&Rfc3339)
        .map_err(|_| Code::Internal)?;
    let serial = hex::encode_upper(body.serial_number.as_bytes());
    output.progress("downloading_profiles", 100);
    Ok(
        json!({"activeAnisetteUrl": url, "anisetteStateBase64": storage.state().unwrap_or_default(), "profiles": profiles,
        "certificate": {"sha1": hex::encode_upper(Sha1::digest(&der)), "serialNumber": serial.trim_start_matches('0'), "teamId": team.team_id,
            "notAfter": not_after, "certDerBase64": BASE64_STANDARD.encode(&der), "privateKeyPkcs8Base64": storage.export(&key_name).ok_or(Code::Internal)?, "newlyGenerated": generated}}),
    )
}
