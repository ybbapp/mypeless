use idevice::usbmuxd::UsbmuxdAddr;
use serde::Deserialize;
use serde_json::{Value, json};
use std::time::Duration;

#[derive(Deserialize)]
pub struct Params {}

pub fn endpoint() -> String {
    match UsbmuxdAddr::default() {
        #[cfg(unix)]
        UsbmuxdAddr::UnixSocket(path) => path,
        UsbmuxdAddr::TcpSocket(address) => address.to_string(),
    }
}

pub fn version() -> Value {
    json!({"helperVersion": env!("CARGO_PKG_VERSION"), "protocolVersion": crate::protocol::VERSION})
}

pub async fn run() -> Value {
    let available = matches!(
        tokio::time::timeout(
            Duration::from_millis(500),
            UsbmuxdAddr::default().to_socket()
        )
        .await,
        Ok(Ok(_))
    );
    let mut response = version();
    response["usbmuxd"] = json!({"available": available, "endpoint": endpoint(), "error": if available { "" } else { "usbmuxd_unavailable" }});
    response
}
