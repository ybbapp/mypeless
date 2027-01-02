use crate::error::{Code, Error, Result};
use apple_codesign_quick::{
    Bundle, BundleInputs, BundleSigner, CmsSigner, CodeSignError, ProvisioningProfile,
    RustCryptoCmsSigner, SigningIdentity, read_macho_entitlements,
};
use base64::prelude::*;
use serde::Deserialize;
use serde_json::json;
use sha1::{Digest, Sha1};
use std::{
    collections::BTreeMap,
    fs,
    path::{Path, PathBuf},
};
use zeroize::Zeroizing;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Params {
    app_path: PathBuf,
    cert_der_base64: String,
    private_key_pkcs8_base64: Zeroizing<String>,
    bundles: BTreeMap<String, Files>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Files {
    entitlements_path: PathBuf,
    mobileprovision_path: PathBuf,
}

impl From<CodeSignError> for Error {
    fn from(_: CodeSignError) -> Self {
        Code::Internal.into()
    }
}

fn native_path(posix: &str) -> Result<PathBuf> {
    if posix.is_empty() {
        return Ok(PathBuf::new());
    }
    if posix.split('/').any(|part| {
        matches!(part, "" | "." | "..")
            || part.contains(['\\', ':', '\0'])
            || part.ends_with([' ', '.'])
    }) {
        return Err(Code::Invalid.into());
    }
    Ok(posix.split('/').collect())
}

fn verify(root: &Path, inputs: &BTreeMap<PathBuf, BundleInputs>) -> Result<()> {
    for (relative, expected) in inputs {
        let path = root.join(relative);
        let bundle = Bundle::open(&path).map_err(|_| Code::Entitlements)?;
        if read_macho_entitlements(&bundle.executable_path())
            .map_err(|_| Code::Entitlements)?
            .as_ref()
            != Some(&expected.entitlements)
            || fs::read(path.join("embedded.mobileprovision"))
                .ok()
                .as_deref()
                != expected.profile.as_deref()
        {
            return Err(Code::Entitlements.into());
        }
    }
    Ok(())
}

pub fn run(params: Params) -> Result {
    if !params.bundles.contains_key("") {
        return Err(Code::Invalid.into());
    }
    let root = params.app_path.canonicalize().map_err(|_| Code::Invalid)?;
    let mut bundle = Bundle::open(&root)?;
    let inputs = params
        .bundles
        .iter()
        .map(|(relative, paths)| {
            let normalized = native_path(relative)?;
            let target = root
                .join(&normalized)
                .canonicalize()
                .map_err(|_| Code::Invalid)?;
            if !target.starts_with(&root) {
                return Err(Code::Invalid.into());
            }
            let entitlements =
                plist::from_file(&paths.entitlements_path).map_err(|_| Code::Invalid)?;
            let profile = fs::read(&paths.mobileprovision_path).map_err(|_| Code::Invalid)?;
            Ok((
                normalized,
                BundleInputs {
                    entitlements,
                    profile: Some(profile),
                },
            ))
        })
        .collect::<Result<BTreeMap<_, _>>>()?;
    let host = inputs.get(Path::new("")).ok_or(Code::Invalid)?;
    let app_id = host
        .entitlements
        .get("application-identifier")
        .and_then(plist::Value::as_string)
        .ok_or(Code::Entitlements)?;
    if app_id
        .split_once('.')
        .is_none_or(|(_, bundle_id)| bundle_id != bundle.identifier())
    {
        return Err(Code::Entitlements.into());
    }
    let shared_group = format!("{app_id}.ime.config");
    if inputs.values().any(|input| {
        !input
            .entitlements
            .get("keychain-access-groups")
            .and_then(plist::Value::as_array)
            .is_some_and(|groups| {
                groups
                    .iter()
                    .any(|group| group.as_string() == Some(&shared_group))
            })
    }) {
        return Err(Code::Entitlements.into());
    }
    let profile = ProvisioningProfile::parse(host.profile.as_deref().ok_or(Code::Invalid)?)?;
    let key = Zeroizing::new(
        BASE64_STANDARD
            .decode(params.private_key_pkcs8_base64.as_bytes())
            .map_err(|_| Code::Invalid)?,
    );
    let cert = BASE64_STANDARD
        .decode(params.cert_der_base64)
        .map_err(|_| Code::Invalid)?;
    let cms = RustCryptoCmsSigner::from_der(&key, &cert, profile.certificate_chain_der())?;
    drop(key);
    let team_id = cms.team_id().ok_or(Code::Invalid)?;
    if team_id != profile.team_id() {
        return Err(Code::Invalid.into());
    }
    let signer = BundleSigner {
        identity: SigningIdentity::certificate(&cms)?,
        bundles: inputs,
    };
    signer.sign(&mut bundle)?;
    verify(&root, &signer.bundles)?;
    Ok(
        json!({"signedBundles": params.bundles.keys().collect::<Vec<_>>(), "teamId": team_id, "certSha1": hex::encode_upper(Sha1::digest(cert))}),
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use cms::{
        content_info::{CmsVersion, ContentInfo},
        signed_data::{EncapsulatedContentInfo, SignedData, SignerInfos},
    };
    use const_oid::db::rfc5911::{ID_DATA, ID_SIGNED_DATA};
    use rsa::pkcs8::EncodePrivateKey;
    use x509_cert::der::{
        Encode,
        asn1::{Any, OctetString},
    };

    const TEAM: &str = "ABCDE12345";
    const GROUP: &str = "ABCDE12345.com.example.remote.ime.config";

    fn synthetic_profile(entitlements: &plist::Dictionary) -> Vec<u8> {
        let mut profile = plist::Dictionary::new();
        profile.insert(
            "TeamIdentifier".into(),
            plist::Value::Array(vec![TEAM.into()]),
        );
        profile.insert(
            "Entitlements".into(),
            plist::Value::Dictionary(entitlements.clone()),
        );
        let mut xml = Vec::new();
        plist::to_writer_xml(&mut xml, &profile).unwrap();
        let signed = SignedData {
            version: CmsVersion::V1,
            digest_algorithms: Default::default(),
            encap_content_info: EncapsulatedContentInfo {
                econtent_type: ID_DATA,
                econtent: Some(Any::encode_from(&OctetString::new(xml).unwrap()).unwrap()),
            },
            certificates: None,
            crls: None,
            signer_infos: SignerInfos(Default::default()),
        };
        ContentInfo {
            content_type: ID_SIGNED_DATA,
            content: Any::encode_from(&signed).unwrap(),
        }
        .to_der()
        .unwrap()
    }

    fn synthetic_macho() -> Vec<u8> {
        let mut binary = vec![0; 512];
        for (offset, value) in [
            (0, 0xfeedfacf_u32),
            (4, 0x0100000c),
            (12, 2),
            (16, 3),
            (20, 160),
            (176, 0x1d),
            (180, 16),
            (184, 512),
        ] {
            binary[offset..offset + 4].copy_from_slice(&value.to_le_bytes());
        }
        for (offset, name, file_offset, size) in
            [(32, "__TEXT", 0_u64, 512_u64), (104, "__LINKEDIT", 512, 0)]
        {
            binary[offset..offset + 4].copy_from_slice(&0x19_u32.to_le_bytes());
            binary[offset + 4..offset + 8].copy_from_slice(&72_u32.to_le_bytes());
            binary[offset + 8..offset + 8 + name.len()].copy_from_slice(name.as_bytes());
            binary[offset + 32..offset + 40]
                .copy_from_slice(&size.next_multiple_of(0x4000).to_le_bytes());
            binary[offset + 40..offset + 48].copy_from_slice(&file_offset.to_le_bytes());
            binary[offset + 48..offset + 56].copy_from_slice(&size.to_le_bytes());
        }
        binary
    }

    #[test]
    fn posix_to_native() {
        assert_eq!(native_path("").unwrap(), PathBuf::new());
        let expected = Path::new("PlugIns").join("MypelessKeyboard.appex");
        assert_eq!(
            native_path("PlugIns/MypelessKeyboard.appex")
                .unwrap()
                .as_os_str(),
            expected.as_os_str()
        );
        for bad in [
            "/PlugIns",
            "PlugIns/../host",
            "PlugIns//host",
            "C:/host",
            "PlugIns\\host",
            "PlugIns/host.",
        ] {
            assert_eq!(native_path(bad).unwrap_err().code, Code::Invalid.wire());
        }
    }

    #[test]
    fn signs_explicit_entitlements_and_detects_tampering() {
        let temp = tempfile::tempdir().unwrap();
        let root = temp.path().join("Mypeless Remote.app");
        let nested = "PlugIns/MypelessKeyboard.appex";
        let private_key = rsa::RsaPrivateKey::new(&mut rand::thread_rng(), 2048).unwrap();
        let key = private_key.to_pkcs8_der().unwrap();
        let pem = private_key
            .to_pkcs8_pem(rsa::pkcs8::LineEnding::LF)
            .unwrap();
        let pair =
            rcgen::KeyPair::from_pkcs8_pem_and_sign_algo(&pem, &rcgen::PKCS_RSA_SHA256).unwrap();
        let mut cert_params = rcgen::CertificateParams::default();
        cert_params
            .distinguished_name
            .push(rcgen::DnType::OrganizationalUnitName, TEAM);
        let cert = cert_params.self_signed(&pair).unwrap();
        let mut bundles = BTreeMap::new();
        let mut expected = BTreeMap::new();
        for (relative, id, executable) in [
            ("", "com.example.remote", "Host"),
            (nested, "com.example.remote.keyboard", "Keyboard"),
        ] {
            let path = root.join(native_path(relative).unwrap());
            fs::create_dir_all(&path).unwrap();
            let mut info = plist::Dictionary::new();
            info.insert("CFBundleIdentifier".into(), id.into());
            info.insert("CFBundleExecutable".into(), executable.into());
            plist::to_file_binary(path.join("Info.plist"), &info).unwrap();
            fs::write(path.join(executable), synthetic_macho()).unwrap();
            let mut entitlements = plist::Dictionary::new();
            let app_id = format!("{TEAM}.{id}");
            entitlements.insert("application-identifier".into(), app_id.clone().into());
            entitlements.insert(
                "keychain-access-groups".into(),
                plist::Value::Array(vec![app_id.into(), GROUP.into()]),
            );
            let entitlements_path = temp.path().join(format!("{executable}.plist"));
            plist::to_file_xml(&entitlements_path, &entitlements).unwrap();
            let profile = synthetic_profile(&entitlements);
            let mobileprovision_path = temp.path().join(format!("{executable}.mobileprovision"));
            fs::write(&mobileprovision_path, &profile).unwrap();
            bundles.insert(
                relative.into(),
                Files {
                    entitlements_path,
                    mobileprovision_path,
                },
            );
            expected.insert(
                native_path(relative).unwrap(),
                BundleInputs {
                    entitlements,
                    profile: Some(profile),
                },
            );
        }
        let response = run(Params {
            app_path: root.clone(),
            cert_der_base64: BASE64_STANDARD.encode(cert.der()),
            private_key_pkcs8_base64: Zeroizing::new(BASE64_STANDARD.encode(key.as_bytes())),
            bundles,
        })
        .unwrap();
        assert_eq!(response["signedBundles"], json!(["", nested]));
        assert_eq!(response["teamId"], TEAM);
        verify(&root, &expected).unwrap();
        let host = expected.get_mut(Path::new("")).unwrap();
        host.entitlements.remove("keychain-access-groups");
        assert_eq!(
            verify(&root, &expected).unwrap_err().code,
            Code::Entitlements.wire()
        );
    }
}
