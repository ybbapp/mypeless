use idevice::IdeviceError;
use isideload::SideloadError;
use rootcause::Report;
use serde::Serialize;
use serde_json::{Map, Value};

macro_rules! errors {
    ($($variant:ident => ($code:literal, $message:literal)),+ $(,)?) => {
        #[derive(Clone, Copy, Debug, PartialEq, Eq)]
        pub enum Code { $($variant),+ }
        impl Code {
            pub fn wire(self) -> &'static str { match self { $(Self::$variant => $code),+ } }
            fn message(self) -> &'static str { match self { $(Self::$variant => $message),+ } }
        }
    };
}

errors! {
    TwoFactor => ("auth_2fa_required", "Apple requires two-factor authentication"),
    Credentials => ("auth_invalid_credentials", "Apple rejected the credentials"),
    Session => ("auth_session_expired", "The Apple developer session has expired"),
    LockedAccount => ("auth_account_locked", "Apple locked the account or requires a password reset"),
    Anisette => ("anisette_unavailable", "No Anisette server could supply headers"),
    Resync => ("anisette_resync", "Anisette resynchronization failed"),
    Rate => ("gsa_rate_limited", "Apple is throttling requests"),
    Mux => ("usbmuxd_unavailable", "The local usbmuxd service is unavailable"),
    Offline => ("device_not_found", "The device is not connected"),
    Unpaired => ("device_unpaired", "The device has not trusted this computer"),
    LockedDevice => ("device_locked", "The device is locked"),
    DeveloperMode => ("developer_mode_disabled", "Developer Mode is disabled on the device"),
    AppLimit => ("app_id_limit", "The Apple account reached its App ID limit"),
    CertLimit => ("cert_limit", "The Apple account reached its development certificate limit"),
    Entitlements => ("sign_entitlements_mismatch", "The signed bundle does not match the requested inputs"),
    Install => ("install_verification_failed", "The installed app could not be verified"),
    Cancelled => ("cancelled", "The operation was cancelled"),
    Invalid => ("invalid_request", "The request does not match the helper protocol"),
    Internal => ("internal_error", "The helper could not complete the operation"),
}

impl std::fmt::Display for Code {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter.write_str(self.message())
    }
}

impl std::error::Error for Code {}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Error {
    pub code: &'static str,
    message: &'static str,
    apple_code: Option<i64>,
    retryable: bool,
    pub details: Map<String, Value>,
}

pub type Result<T = Value> = std::result::Result<T, Error>;

impl From<Code> for Error {
    fn from(code: Code) -> Self {
        Self {
            code: code.wire(),
            message: code.message(),
            apple_code: None,
            retryable: matches!(
                code,
                Code::Anisette | Code::Session | Code::Mux | Code::Offline | Code::LockedDevice
            ),
            details: Map::new(),
        }
    }
}

impl From<IdeviceError> for Error {
    fn from(error: IdeviceError) -> Self {
        Self::from(&error)
    }
}

impl From<&IdeviceError> for Error {
    fn from(error: &IdeviceError) -> Self {
        use IdeviceError::*;
        match error {
            InvalidHostID | UserDeniedPairing | PairingDialogResponsePending => Code::Unpaired,
            DeviceLocked | PasswordProtected => Code::LockedDevice,
            DeveloperModeNotEnabled => Code::DeveloperMode,
            ApplicationVerificationFailed(_) => Code::Install,
            InstallationProxy(
                idevice::installation_proxy::InstallationProxyError::OperationFailed(_),
            ) => Code::Install,
            DeviceNotFound => Code::Offline,
            Socket(error)
                if matches!(
                    error.kind(),
                    std::io::ErrorKind::ConnectionRefused | std::io::ErrorKind::NotFound
                ) =>
            {
                Code::Mux
            }
            _ => Code::Internal,
        }
        .into()
    }
}

fn apple(code: i64, message: &str) -> Error {
    let kind = match code {
        -20751 => Code::LockedAccount,
        -20209 if message.to_ascii_lowercase().contains("lock") => Code::LockedAccount,
        -20101 | -20209 => Code::Credentials,
        1100 | 401 => Code::Session,
        434 => Code::Resync,
        429 | 503 | -80045 => Code::Rate,
        9401 | 9412 => Code::AppLimit,
        7460 => Code::CertLimit,
        _ => Code::Internal,
    };
    Error {
        apple_code: Some(code),
        ..kind.into()
    }
}

pub fn status(status: u16) -> Error {
    apple(status.into(), "")
}

impl From<Report> for Error {
    fn from(report: Report) -> Self {
        let mut fallback = Code::Internal;
        for cause in report.iter_reports() {
            if let Some(error) = cause.downcast_current_context::<SideloadError>() {
                match error {
                    SideloadError::AuthWithMessage(code, message)
                    | SideloadError::DeveloperError(code, message) => return apple(*code, message),
                    SideloadError::IdeviceError(error) => return error.into(),
                    _ => (),
                }
            }
            if let Some(error) = cause.downcast_current_context::<IdeviceError>() {
                return error.into();
            }
            if let Some(status) = cause
                .downcast_current_context::<reqwest::Error>()
                .and_then(reqwest::Error::status)
            {
                let mapped = apple(status.as_u16().into(), "");
                if mapped.code != Code::Internal.wire() {
                    return mapped;
                }
            }
            if let Some(status) = cause
                .downcast_current_context::<reqwest_middleware::Error>()
                .and_then(reqwest_middleware::Error::status)
            {
                let mapped = apple(status.as_u16().into(), "");
                if mapped.code != Code::Internal.wire() {
                    return mapped;
                }
            }
            if let Some(error) = cause.downcast_current_context::<Code>() {
                return (*error).into();
            }
            let text = cause.format_current_context().to_string();
            if text == "Anisette resync failed" {
                return Code::Resync.into();
            }
            if text == "Received 429 Too Many Requests, no retries left" {
                return apple(429, "");
            }
            if text.starts_with("Negotiation failed, server proof mismatch:") {
                fallback = Code::Credentials;
            }
        }
        fallback.into()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn maps_apple_errors_without_exposing_upstream_text() {
        for (number, kind) in [
            (-20101, Code::Credentials),
            (-20209, Code::LockedAccount),
            (-20751, Code::LockedAccount),
            (1100, Code::Session),
            (401, Code::Session),
            (434, Code::Resync),
            (429, Code::Rate),
            (503, Code::Rate),
            (-80045, Code::Rate),
            (9401, Code::AppLimit),
            (9412, Code::AppLimit),
            (7460, Code::CertLimit),
            (123, Code::Internal),
        ] {
            let upstream = SideloadError::DeveloperError(number, "locked secret-fixture".into());
            let mapped = Error::from(Report::<SideloadError>::new(upstream).into_dynamic());
            assert_eq!(mapped.code, kind.wire());
            assert_eq!(mapped.apple_code, Some(number));
            assert!(
                !serde_json::to_string(&mapped)
                    .unwrap()
                    .contains("secret-fixture")
            );
        }
        assert_eq!(
            apple(-20209, "password mismatch").code,
            Code::Credentials.wire()
        );
    }

    #[test]
    fn maps_device_and_transport_errors() {
        for (error, code) in [
            (IdeviceError::InvalidHostID, Code::Unpaired),
            (IdeviceError::UserDeniedPairing, Code::Unpaired),
            (IdeviceError::PairingDialogResponsePending, Code::Unpaired),
            (IdeviceError::DeviceLocked, Code::LockedDevice),
            (IdeviceError::PasswordProtected, Code::LockedDevice),
            (IdeviceError::DeveloperModeNotEnabled, Code::DeveloperMode),
            (IdeviceError::DeviceNotFound, Code::Offline),
            (
                IdeviceError::ApplicationVerificationFailed("secret-fixture".into()),
                Code::Install,
            ),
            (
                IdeviceError::Socket(std::io::ErrorKind::ConnectionRefused.into()),
                Code::Mux,
            ),
        ] {
            let upstream = SideloadError::IdeviceError(error);
            assert_eq!(
                Error::from(Report::<SideloadError>::new(upstream).into_dynamic()).code,
                code.wire()
            );
        }
    }
}
