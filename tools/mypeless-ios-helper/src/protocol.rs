use crate::error::{Code, Result};
use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::{Value, json, value::RawValue};
use std::io::{self, BufRead, Write};
use tokio::sync::{mpsc, watch};
use zeroize::Zeroizing;

const LIMIT: usize = 16 * 1024 * 1024;
pub const VERSION: u32 = 1;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Request<'line> {
    pub protocol_version: u32,
    pub id: String,
    pub cmd: String,
    #[serde(borrow)]
    pub params: &'line RawValue,
}

pub type Line = Zeroizing<Vec<u8>>;

fn read_line(reader: &mut impl BufRead) -> io::Result<Option<Line>> {
    let mut line = Zeroizing::new(Vec::new());
    loop {
        let buffer = reader.fill_buf()?;
        if buffer.is_empty() {
            return if line.is_empty() {
                Ok(None)
            } else {
                Err(io::ErrorKind::InvalidData.into())
            };
        }
        let newline = buffer.iter().position(|byte| *byte == b'\n');
        let count = newline.unwrap_or(buffer.len());
        if line.len() + count > LIMIT {
            return Err(io::ErrorKind::InvalidData.into());
        }
        line.extend_from_slice(&buffer[..count]);
        reader.consume(count + usize::from(newline.is_some()));
        if newline.is_some() {
            return Ok(Some(line));
        }
    }
}

pub fn start_input() -> (mpsc::Receiver<io::Result<Line>>, watch::Receiver<bool>) {
    let (sender, receiver) = mpsc::channel(1);
    let (closed, eof) = watch::channel(false);
    std::thread::spawn(move || {
        let mut stdin = io::stdin().lock();
        loop {
            match read_line(&mut stdin) {
                Ok(Some(line)) => {
                    if sender.blocking_send(Ok(line)).is_err() {
                        break;
                    }
                }
                Ok(None) => {
                    closed.send_replace(true);
                    break;
                }
                Err(error) => {
                    let _ = sender.blocking_send(Err(error));
                    break;
                }
            }
        }
    });
    (receiver, eof)
}

pub fn decode<T: DeserializeOwned>(raw: &RawValue) -> Result<T> {
    if !raw.get().starts_with('{') {
        return Err(Code::Invalid.into());
    }
    serde_json::from_str(raw.get()).map_err(|_| Code::Invalid.into())
}

pub fn write(frame: &impl Serialize) -> io::Result<()> {
    let mut line = Zeroizing::new(serde_json::to_vec(frame).map_err(io::Error::other)?);
    if line.len() > LIMIT {
        return Err(io::ErrorKind::InvalidData.into());
    }
    line.push(b'\n');
    let mut stdout = io::stdout().lock();
    stdout.write_all(&line)?;
    stdout.flush()
}

#[derive(Clone)]
pub struct Output(pub String);

impl Output {
    pub fn event(&self, event: &str, data: Value) -> io::Result<()> {
        write(&json!({"id": self.0, "type": "event", "event": event, "data": data}))
    }

    pub fn progress(&self, stage: &str, percent: u64) {
        let _ = self.event("progress", json!({"stage": stage, "percent": percent}));
    }

    pub fn finish(&self, result: Result) -> io::Result<()> {
        #[derive(Serialize)]
        #[serde(tag = "type", rename_all = "lowercase")]
        enum Terminal<'frame> {
            Ok {
                id: &'frame str,
                data: Value,
            },
            Error {
                id: &'frame str,
                error: crate::error::Error,
            },
        }
        write(&match result {
            Ok(data) => Terminal::Ok { id: &self.0, data },
            Err(error) => Terminal::Error { id: &self.0, error },
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn bounded_line_and_decode() {
        let mut input = io::Cursor::new(
            b"{\"protocolVersion\":1,\"id\":\"req\",\"cmd\":\"doctor\",\"params\":{}}\r\n",
        );
        let line = read_line(&mut input).unwrap().unwrap();
        let request: Request = serde_json::from_slice(&line).unwrap();
        assert_eq!(
            (
                request.protocol_version,
                request.id.as_str(),
                request.cmd.as_str()
            ),
            (1, "req", "doctor")
        );
        assert_eq!(decode::<Value>(request.params).unwrap(), json!({}));
        assert!(read_line(&mut input).unwrap().is_none());
        let oversized = vec![b' '; LIMIT + 1];
        assert_eq!(
            read_line(&mut io::Cursor::new(oversized))
                .unwrap_err()
                .kind(),
            io::ErrorKind::InvalidData
        );
        assert!(read_line(&mut io::Cursor::new(b"{}")).is_err());
    }
}
