mod auth;
mod devices;
pub mod doctor;
mod install;
mod provision;
mod sign;

use crate::{
    error::{Code, Result},
    protocol::{self, Output, Request},
    storage::InMemoryStorage,
};
use serde_json::Value;
use std::{io, sync::Arc, time::Duration};
use tokio::sync::{Mutex, mpsc, watch};

type Input = Arc<Mutex<mpsc::Receiver<io::Result<protocol::Line>>>>;

pub async fn run() -> io::Result<()> {
    let (mut input, mut eof) = protocol::start_input();
    let Some(line) = input.recv().await else {
        return Output(String::new()).finish(Err(Code::Invalid.into()));
    };
    let Ok(line) = line else {
        return Output(String::new()).finish(Err(Code::Invalid.into()));
    };
    let Ok(request) = serde_json::from_slice::<Request>(&line) else {
        return Output(String::new()).finish(Err(Code::Invalid.into()));
    };
    let output = Output(request.id.clone());
    if request.protocol_version != protocol::VERSION
        || request.id.is_empty()
        || request.id.len() > 256
    {
        return output.finish(Err(Code::Invalid.into()));
    }
    let storage = InMemoryStorage::default();
    let timeout = match request.cmd.as_str() {
        "doctor" => 10,
        "devices" | "lookup" => 15,
        "auth-login" => match protocol::decode::<auth::Params>(request.params) {
            Ok(params) if params.allow_interactive_2fa => 180,
            _ => 45,
        },
        "provision" | "sign" => 90,
        "install" => 240,
        _ => return output.finish(Err(Code::Invalid.into())),
    };
    let input = Arc::new(Mutex::new(input));
    let (rate_signal, mut rate) = watch::channel(0);
    let mut result = tokio::select! {
        biased;
        _ = termination() => Err(Code::Cancelled.into()),
        Ok(status) = rate.wait_for(|status| *status != 0) => Err(crate::error::status(*status)),
        Ok(_) = eof.wait_for(|closed| *closed), if request.cmd != "doctor" => Err(Code::Cancelled.into()),
        result = tokio::time::timeout(Duration::from_secs(timeout), dispatch(&request, &output, input, &storage, rate_signal)) => {
            result.unwrap_or_else(|_| Err(Code::Cancelled.into()))
        }
    };
    if *rate.borrow() != 0 {
        result = Err(crate::error::status(*rate.borrow()));
    }
    if let (Err(error), Some(state)) = (&mut result, storage.state()) {
        error
            .details
            .insert("anisetteStateBase64".into(), Value::String(state));
    }
    output.finish(result)
}

async fn dispatch(
    request: &Request<'_>,
    output: &Output,
    input: Input,
    storage: &InMemoryStorage,
    rate: watch::Sender<u16>,
) -> Result {
    let params = request.params;
    match request.cmd.as_str() {
        "doctor" => {
            protocol::decode::<doctor::Params>(params)?;
            Ok(doctor::run().await)
        }
        "devices" => devices::run(protocol::decode(params)?).await,
        "lookup" => devices::lookup(protocol::decode(params)?).await,
        "auth-login" => {
            auth::run(
                protocol::decode(params)?,
                output.clone(),
                input,
                storage,
                rate,
            )
            .await
        }
        "provision" => provision::run(protocol::decode(params)?, output, storage, rate).await,
        "sign" => {
            let params = protocol::decode(params)?;
            output.progress("signing", 0);
            let result = tokio::task::spawn_blocking(move || sign::run(params))
                .await
                .map_err(|_| Code::Internal)??;
            output.progress("verifying", 100);
            Ok(result)
        }
        "install" => install::run(protocol::decode(params)?, output).await,
        _ => Err(Code::Invalid.into()),
    }
}

async fn termination() {
    #[cfg(unix)]
    {
        if let Ok(mut signal) =
            tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
        {
            tokio::select! { _ = signal.recv() => {}, _ = tokio::signal::ctrl_c() => {} }
            return;
        }
    }
    #[cfg(windows)]
    {
        if let Ok(mut signal) = tokio::signal::windows::ctrl_break() {
            tokio::select! { _ = signal.recv() => {}, _ = tokio::signal::ctrl_c() => {} }
            return;
        }
    }
    let _ = tokio::signal::ctrl_c().await;
}
