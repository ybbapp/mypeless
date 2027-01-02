mod commands;
mod error;
mod protocol;
mod storage;

#[allow(deprecated)]
fn main() -> std::process::ExitCode {
    let _ = rustls::crypto::ring::default_provider().install_default();
    std::panic::set_hook(Box::new(|_| {}));
    let mut args = std::env::args_os().skip(1);
    let flag = args.next();
    let result = if args.next().is_some() {
        Err(std::io::ErrorKind::InvalidInput.into())
    } else if flag.as_deref() == Some(std::ffi::OsStr::new("--version")) {
        protocol::write(&commands::doctor::version())
    } else if flag.is_none() || flag.as_deref() == Some(std::ffi::OsStr::new("--stdio")) {
        match tokio::runtime::Builder::new_multi_thread()
            .enable_all()
            .build()
        {
            Ok(runtime) => {
                let result = runtime.block_on(commands::run());
                runtime.shutdown_background();
                result
            }
            Err(error) => Err(error),
        }
    } else {
        Err(std::io::ErrorKind::InvalidInput.into())
    };
    if result.is_ok() {
        std::process::ExitCode::SUCCESS
    } else {
        std::process::ExitCode::FAILURE
    }
}
