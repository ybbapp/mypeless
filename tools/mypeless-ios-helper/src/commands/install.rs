use super::devices;
use crate::{
    error::{Code, Result},
    protocol::Output,
};
use isideload::sideload::install::install_app;
use serde::Deserialize;
use serde_json::json;
use std::{
    path::PathBuf,
    sync::atomic::{AtomicU64, Ordering},
};

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Params {
    udid: String,
    app_path: PathBuf,
    bundle_id: String,
}

pub async fn run(params: Params, output: &Output) -> Result {
    let info: plist::Dictionary =
        plist::from_file(params.app_path.join("Info.plist")).map_err(|_| Code::Invalid)?;
    if params.bundle_id.is_empty()
        || devices::string(&info, "CFBundleIdentifier") != params.bundle_id
    {
        return Err(Code::Invalid.into());
    }
    let expected = devices::app(&info).ok_or(Code::Invalid)?;
    let device = devices::find(&params.udid).await?;
    let provider = devices::trusted_provider(&device).await?;
    let previous = AtomicU64::new(0);
    output.progress("uploading", 0);
    install_app(&provider, &params.app_path, |progress| {
        let progress = progress.min(99);
        let last = previous.load(Ordering::Relaxed);
        if progress >= last + 2 || (last < 70 && progress >= 70) {
            previous.store(progress, Ordering::Relaxed);
            output.progress(
                if progress < 70 {
                    "uploading"
                } else {
                    "installing"
                },
                progress,
            );
        }
    })
    .await?;
    if previous.load(Ordering::Relaxed) < 70 {
        output.progress("installing", 70);
    }
    output.progress("verifying", 99);
    let installed = devices::apps(&provider, vec![params.bundle_id.clone()])
        .await
        .map_err(|_| Code::Install)?;
    if installed.get(&params.bundle_id) != Some(&expected) {
        return Err(Code::Install.into());
    }
    output.progress("verifying", 100);
    Ok(
        json!({"udid": device.udid, "transport": devices::transport(&device), "bundleId": params.bundle_id,
        "installedVersion": expected.version, "installedBuild": expected.build}),
    )
}
