use serde_json::{Value, json};
use std::{
    io::Write,
    process::{Command, Stdio},
};

const HELPER: &str = env!("CARGO_BIN_EXE_mypeless-ios-helper");

fn request(request: Value) -> Value {
    let mut child = Command::new(HELPER)
        .arg("--stdio")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .unwrap();
    let mut stdin = child.stdin.take().unwrap();
    writeln!(stdin, "{request}").unwrap();
    let output = child.wait_with_output().unwrap();
    drop(stdin);
    assert!(output.status.success());
    assert!(output.stderr.is_empty());
    let stdout = std::str::from_utf8(&output.stdout).unwrap();
    assert_eq!(stdout.lines().count(), 1);
    serde_json::from_str(stdout).unwrap()
}

#[test]
fn real_version_and_doctor() {
    let output = Command::new(HELPER).arg("--version").output().unwrap();
    assert!(output.status.success());
    assert!(output.stderr.is_empty());
    let version: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(
        version,
        json!({"helperVersion": env!("CARGO_PKG_VERSION"), "protocolVersion": 1})
    );
    let doctor = request(json!({"protocolVersion":1,"id":"doctor","cmd":"doctor","params":{}}));
    assert_eq!(doctor["type"], "ok");
    assert_eq!(doctor["id"], "doctor");
    assert_eq!(doctor["data"]["helperVersion"], version["helperVersion"]);
    assert_eq!(doctor["data"]["protocolVersion"], 1);
    assert!(doctor["data"]["usbmuxd"]["available"].is_boolean());
    assert_eq!(
        doctor["data"]["usbmuxd"]["endpoint"],
        if cfg!(windows) {
            "127.0.0.1:27015"
        } else {
            "/var/run/usbmuxd"
        }
    );
}

#[test]
fn rejects_unknown_command_and_protocol_without_echoing_secrets() {
    for (version, cmd) in [
        (1, "unknown"),
        (2, "doctor"),
        (1, "auth-login"),
        (1, "provision"),
        (1, "sign"),
    ] {
        let error = request(
            json!({"protocolVersion":version,"id":"test","cmd":cmd,"params":{
                "password":"password-fixture", "privateKeyPkcs8Base64":"private-key-fixture", "appToken":"token-fixture"
            }}),
        );
        assert_eq!(error["type"], "error");
        assert_eq!(error["id"], "test");
        assert_eq!(error["error"]["code"], "invalid_request");
        assert!(!error.to_string().contains("-fixture"));
    }
}

#[test]
fn expired_session_returns_anisette_state_but_not_other_credentials() {
    use base64::prelude::*;
    let mut xml = Vec::new();
    plist::to_writer_xml(&mut xml, &plist::Dictionary::new()).unwrap();
    let state = BASE64_STANDARD.encode(xml);
    let result = request(
        json!({"protocolVersion":1,"id":"expired","cmd":"provision","params":{
            "email":"test@example.com", "teamId":"ABCDE12345", "machineName":"Mypeless",
            "anisetteUrls":["http://127.0.0.1"], "anisetteStateBase64":state,
            "session":{"adsid":"fixture-adsid","appToken":{"token":"fixture-token","duration":3600,"expiry":1}},
            "device":{"udid":"fixture-device","name":"Phone"},
            "components":[{"name":"host","bundleId":"com.example.app","appName":"Host"},
                {"name":"keyboard","bundleId":"com.example.app.keyboard","appName":"Keyboard"}]
        }}),
    );
    assert_eq!(result["error"]["code"], "auth_session_expired");
    assert_eq!(result["error"]["details"]["anisetteStateBase64"], state);
    assert!(!result.to_string().contains("fixture-"));
}
