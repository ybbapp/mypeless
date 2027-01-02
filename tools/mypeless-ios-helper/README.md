# Mypeless iOS helper

One process per command. `--version` prints version JSON without touching the
network or device. For `--stdio`, write one protocol-v1 JSON line and keep stdin
open until the terminal response (`doctor` also supports a one-line shell pipe).
For interactive login only, send `2fa-response` lines on that same pipe. Closing
stdin cancels an active command; `SIGTERM`/Ctrl-C (Ctrl-Break on Windows) also
cancel it. No secrets are accepted in arguments or environment variables. The
caller owns persistence of credentials and should save any Anisette state
returned on errors as well as successes.

```sh
cargo test --manifest-path tools/mypeless-ios-helper/Cargo.toml
cargo clippy --manifest-path tools/mypeless-ios-helper/Cargo.toml --all-targets -- -D warnings
cargo build --release --manifest-path tools/mypeless-ios-helper/Cargo.toml
IOS_HELPER_LOCAL_ONLY=1 scripts/build-ios-helper.sh darwin-arm64
```

## Release prerequisites

The build script also accepts `darwin-x64` and `windows-amd64`. Install the
matching Rust target and linker. On Homebrew Rust, missing cross-target standard
libraries are built from Rust sources; install MinGW for Windows GNU builds.
The script checks the binary architecture with `file` and runs `--version` using
the native OS/CPU, Rosetta, or Wine (`IOS_HELPER_WINDOWS_RUNNER` can override it).
Set `IOS_HELPER_SKIP_FOREIGN_EXEC=1` to skip only foreign execution.
Windows defaults to `x86_64-pc-windows-gnu`; set `IOS_HELPER_WINDOWS_TARGET` to
`x86_64-pc-windows-msvc` for MSVC. The build host needs Python 3 and `tar` or `zip`.
Mac builds default to a real Apple Keychain signature without notarization.
Signing variables come from the environment, `.codesign.local`, then
`~/.config/mypeless/codesign.env`; the identity falls back to Keychain detection.
`RELEASE_SIGN=1` requires Developer ID Application; `NOTARIZE=1` also requires a
`NOTARY_PROFILE` and submits for notarization. Either flag on the publisher
requires both Developer ID and notarization. Local-only archives are not eligible
for publication.

On a pushed `main` or `release/*` commit, pass the directory containing all
three archives to `scripts/release-ios-helper-github.sh`. It requires the Wave
1B Go manifest signer, installed `gh`, and authorization to publish releases.
The signer CLI call is `-ios-helper -version <ver> -tag <tag> -helper-assets <dir>
-manifest <output> -config mygo.json`; `-helper-assets` is the directory containing
the three files named in §3.1. Signing happens before any GitHub mutations. Only
the `ios-helper-v1` manifest is replaced; versioned archives are not clobbered.

## Dependency audit

Use `cargo metadata --locked --format-version 1 --filter-platform <triple>` and
`cargo tree --locked --target <triple>` in this crate. The arm64 and x86-64 macOS
graphs and both Windows amd64 graphs contain no GPL, AGPL, LGPL, missing SPDX
license, `aws-lc-sys`, `openssl-sys`, or `keyring` entries. An unfiltered scan
includes all platforms (even those we do not build): `getrandom`'s UEFI-only
`r-efi` lists `MIT OR Apache-2.0 OR LGPL-2.1-or-later`, so the frozen substring
scan of the full lockfile graph flags that one optional LGPL alternative.
`openssl-sys` also appears in the unfiltered lockfile via the Unix backend of
Windows' `native-tls` dependency; neither it nor `r-efi` is used by the release
targets.
