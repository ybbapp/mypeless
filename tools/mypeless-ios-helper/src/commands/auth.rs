use super::Input;
use crate::{
    error::{Code, Error, Result},
    protocol::Output,
    storage::InMemoryStorage,
};
use isideload::{
    anisette::{AnisetteDataGenerator, remote_v3::RemoteV3AnisetteProvider},
    auth::{
        apple_account::{AppleAccount, TwoFactorCallbackParams, TwoFactorCallbackResponse},
        builder::AppleAccountBuilder,
    },
    dev::developer_session::{DeveloperSession, TeamsApi},
};
use rootcause::Report;
use serde::Deserialize;
use serde_json::json;
use std::{sync::Arc, time::Duration};
use tokio::sync::{RwLock, watch};
use zeroize::Zeroizing;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Params {
    email: String,
    password: Zeroizing<String>,
    anisette_urls: Vec<String>,
    #[serde(default)]
    anisette_state_base64: Zeroizing<String>,
    #[serde(rename = "allowInteractive2FA")]
    pub allow_interactive_2fa: bool,
}

fn provider(url: &str, storage: &InMemoryStorage) -> Result<RemoteV3AnisetteProvider> {
    RemoteV3AnisetteProvider::new(url, Box::new(storage.clone()), "0".into()).map_err(Error::from)
}

struct Throttle(watch::Sender<u16>);

#[async_trait::async_trait]
impl reqwest_middleware::Middleware for Throttle {
    async fn handle(
        &self,
        request: reqwest::Request,
        extensions: &mut http::Extensions,
        next: reqwest_middleware::Next<'_>,
    ) -> reqwest_middleware::Result<reqwest::Response> {
        if *self.0.borrow() != 0 {
            return Err(reqwest_middleware::Error::middleware(Code::Rate));
        }
        let response = next.run(request, extensions).await?;
        let status = response.status().as_u16();
        if matches!(status, 429 | 503) {
            self.0.send_replace(status);
        }
        Ok(response)
    }
}

pub async fn prepare(
    email: &str,
    urls: Vec<String>,
    storage: &InMemoryStorage,
    rate: watch::Sender<u16>,
) -> Result<(AppleAccount, String)> {
    if email
        .split_once('@')
        .is_none_or(|(local, domain)| local.is_empty() || domain.is_empty())
        || email.chars().any(char::is_whitespace)
        || urls.is_empty()
    {
        return Err(Code::Invalid.into());
    }
    let urls = urls
        .into_iter()
        .map(|url| {
            let parsed = reqwest::Url::parse(&url).map_err(|_| Code::Invalid)?;
            let allowed = parsed.scheme() == "https"
                || (parsed.scheme() == "http"
                    && matches!(parsed.host_str(), Some("127.0.0.1" | "localhost")));
            if !allowed
                || parsed.host_str().is_none()
                || !parsed.username().is_empty()
                || parsed.password().is_some()
                || parsed.query().is_some()
                || parsed.fragment().is_some()
            {
                return Err(Code::Invalid.into());
            }
            Ok(url.trim_end_matches('/').to_owned())
        })
        .collect::<Result<Vec<_>>>()?;
    let mut account = AppleAccountBuilder::new(email)
        .err_429_retries(None)
        .anisette_provider(provider(&urls[0], storage)?)
        .build()
        .await?;
    let grandslam = Arc::get_mut(&mut account.grandslam_client).ok_or(Code::Internal)?;
    grandslam.client = reqwest_middleware::ClientBuilder::from_client(grandslam.client.clone())
        .with(Throttle(rate))
        .build();
    for url in urls {
        let mut generator =
            AnisetteDataGenerator::new(Arc::new(RwLock::new(provider(&url, storage)?)));
        if matches!(
            tokio::time::timeout(
                Duration::from_secs(12),
                generator.get_anisette_data(account.grandslam_client.clone())
            )
            .await,
            Ok(Ok(_))
        ) {
            account.anisette_generator = generator;
            return Ok((account, url));
        }
    }
    Err(Code::Anisette.into())
}

#[derive(Deserialize)]
struct Reply<'line> {
    id: &'line str,
    cmd: &'line str,
    params: Action,
}

#[derive(Deserialize)]
#[serde(tag = "action", rename_all = "snake_case")]
enum Action {
    SubmitCode {
        code: Zeroizing<String>,
    },
    SendSms {
        #[serde(rename = "numberId")]
        number_id: u32,
    },
    SendToDevices,
    ResendCode,
    Abort,
}

async fn challenge(
    params: TwoFactorCallbackParams,
    allowed: bool,
    output: Output,
    input: Input,
) -> Result<TwoFactorCallbackResponse> {
    if !allowed {
        return Err(Code::TwoFactor.into());
    }
    output
        .event("2fa_challenge", challenge_data(&params))
        .map_err(|_| Code::Cancelled)?;
    let line = input
        .lock()
        .await
        .recv()
        .await
        .ok_or(Code::Cancelled)?
        .map_err(|_| Code::Invalid)?;
    response(&line, &output.0)
}

fn challenge_data(params: &TwoFactorCallbackParams) -> serde_json::Value {
    let method = if params.unknown {
        "unknown"
    } else if params.sms {
        "sms"
    } else {
        "trusted_device"
    };
    json!({
        "method": method, "unknown": params.unknown, "selectedNumberId": params.selected_number_id,
        "numbers": params.numbers, "lastError": if params.last_error.is_some() { "Apple rejected the last two-factor attempt" } else { "" },
    })
}

fn response(line: &[u8], id: &str) -> Result<TwoFactorCallbackResponse> {
    let reply: Reply = serde_json::from_slice(line).map_err(|_| Code::Invalid)?;
    if reply.id != id || reply.cmd != "2fa-response" {
        return Err(Code::Invalid.into());
    }
    Ok(match reply.params {
        Action::SubmitCode { code }
            if code.len() == 6 && code.bytes().all(|byte| byte.is_ascii_digit()) =>
        {
            TwoFactorCallbackResponse::SubmitCode(code.to_string())
        }
        Action::SubmitCode { .. } => return Err(Code::Invalid.into()),
        Action::SendSms { number_id } => TwoFactorCallbackResponse::SendSms(number_id),
        Action::SendToDevices => TwoFactorCallbackResponse::SendToDevices,
        Action::ResendCode => TwoFactorCallbackResponse::ResendCode,
        Action::Abort => return Err(Code::Cancelled.into()),
    })
}

pub async fn run(
    params: Params,
    output: Output,
    input: Input,
    storage: &InMemoryStorage,
    rate: watch::Sender<u16>,
) -> Result {
    if params.password.is_empty() {
        return Err(Code::Invalid.into());
    }
    storage.import_state(&params.anisette_state_base64)?;
    let (mut account, url) = prepare(&params.email, params.anisette_urls, storage, rate).await?;
    let callback = |challenge_params| {
        let output = output.clone();
        let input = input.clone();
        async move {
            challenge(
                challenge_params,
                params.allow_interactive_2fa,
                output,
                input,
            )
            .await
            .map_err(|error| {
                let code = match error.code {
                    "auth_2fa_required" => Code::TwoFactor,
                    "cancelled" => Code::Cancelled,
                    _ => Code::Invalid,
                };
                Report::<Code>::new(code).into_dynamic()
            })
        }
    };
    account.login(&params.password, callback).await?;
    drop(params.password);
    let mut session = DeveloperSession::from_account(&mut account).await?;
    let teams = session.list_teams().await?.into_iter().map(|team| json!({
        "teamId": team.team_id, "name": team.name.unwrap_or_default(), "type": team.r#type.unwrap_or_default(), "status": team.status.unwrap_or_default(),
    })).collect::<Vec<_>>();
    Ok(
        json!({"email": params.email, "activeAnisetteUrl": url, "anisetteStateBase64": storage.state().unwrap_or_default(),
        "session": {"adsid": session.adsid, "appToken": session.token}, "teams": teams}),
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    fn params(last_error: Option<String>) -> TwoFactorCallbackParams {
        TwoFactorCallbackParams {
            last_error,
            unknown: false,
            sms: true,
            numbers: vec![],
            selected_number_id: Some(1),
        }
    }

    #[tokio::test]
    async fn silent_session_never_waits_for_stdin() {
        let (_sender, receiver) = tokio::sync::mpsc::channel(1);
        let input = Arc::new(tokio::sync::Mutex::new(receiver));
        assert_eq!(
            challenge(params(None), false, Output("test".into()), input)
                .await
                .unwrap_err()
                .code,
            Code::TwoFactor.wire()
        );
    }

    #[tokio::test]
    #[allow(deprecated)]
    async fn http_throttle_stops_subsequent_requests() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let _ = rustls::crypto::ring::default_provider().install_default();
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move {
            let (mut stream, _) = listener.accept().await.unwrap();
            let mut buffer = [0; 512];
            assert_ne!(stream.read(&mut buffer).await.unwrap(), 0);
            stream.write_all(b"HTTP/1.1 429 Too Many Requests\r\nContent-Length: 0\r\nConnection: close\r\n\r\n").await.unwrap();
        });
        let (sender, receiver) = watch::channel(0);
        let client = reqwest_middleware::ClientBuilder::new(
            reqwest::Client::builder().no_proxy().build().unwrap(),
        )
        .with(Throttle(sender))
        .build();
        assert_eq!(
            client.get(&url).send().await.unwrap().status().as_u16(),
            429
        );
        assert_eq!(*receiver.borrow(), 429);
        assert!(matches!(
            client.get(&url).send().await,
            Err(reqwest_middleware::Error::Middleware(_))
        ));
        server.await.unwrap();
    }

    #[test]
    fn params_deserialize_allow_interactive_2fa() {
        let raw = r#"{"email":"alt@example.com","password":"secret","anisetteUrls":["https://ani.iloader.app"],"allowInteractive2FA":true}"#;
        let params: Params = serde_json::from_str(raw).unwrap();
        assert_eq!(params.email, "alt@example.com");
        assert!(params.allow_interactive_2fa);
        assert_eq!(params.anisette_urls, vec!["https://ani.iloader.app"]);
    }

    #[test]
    fn two_factor_rounds_and_cancellation() {
        let frame = |params| {
            serde_json::to_vec(&json!({"id":"test", "cmd":"2fa-response", "params": params}))
                .unwrap()
        };
        assert_eq!(challenge_data(&params(None))["lastError"], "");
        assert!(matches!(
            response(
                &frame(json!({"action":"submit_code","code":"123456"})),
                "test"
            ),
            Ok(TwoFactorCallbackResponse::SubmitCode(_))
        ));
        let retry = challenge_data(&params(Some("-21669: secret-fixture".into())));
        assert_eq!(retry["method"], "sms");
        assert_eq!(retry["selectedNumberId"], 1);
        assert!(!retry["lastError"].as_str().unwrap().is_empty());
        assert!(!retry.to_string().contains("secret-fixture"));
        assert!(matches!(
            response(
                &frame(json!({"action":"submit_code","code":"654321"})),
                "test"
            ),
            Ok(TwoFactorCallbackResponse::SubmitCode(_))
        ));
        assert!(matches!(
            response(&frame(json!({"action":"send_sms","numberId":1})), "test"),
            Ok(TwoFactorCallbackResponse::SendSms(1))
        ));
        assert!(matches!(
            response(&frame(json!({"action":"send_to_devices"})), "test"),
            Ok(TwoFactorCallbackResponse::SendToDevices)
        ));
        assert!(matches!(
            response(&frame(json!({"action":"resend_code"})), "test"),
            Ok(TwoFactorCallbackResponse::ResendCode)
        ));
        assert_eq!(
            response(&frame(json!({"action":"abort"})), "test")
                .unwrap_err()
                .code,
            Code::Cancelled.wire()
        );
        assert_eq!(
            response(
                &frame(json!({"action":"submit_code", "code":"bad"})),
                "test"
            )
            .unwrap_err()
            .code,
            Code::Invalid.wire()
        );
    }
}
