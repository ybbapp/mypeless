#!/usr/bin/env bash
set -euo pipefail

root="$(cd -- "$(dirname -- "$0")/.." && pwd)"
source "$root/scripts/ios-helper-signing.sh"
manifest="$root/tools/mypeless-ios-helper/Cargo.toml"
platform="${1:-darwin-arm64}"
out="${2:-$root/tools/mypeless-ios-helper/target/dist}"
[[ $# -le 2 ]] || { echo 'Usage: build-ios-helper.sh [darwin-arm64|darwin-x64|windows-amd64] [output-dir]' >&2; exit 2; }
name=mypeless-ios-helper
case "$platform" in
    darwin-arm64) target=aarch64-apple-darwin; extension=tar.gz ;;
    darwin-x64) target=x86_64-apple-darwin; extension=tar.gz ;;
    windows-amd64)
        target="${IOS_HELPER_WINDOWS_TARGET:-x86_64-pc-windows-gnu}"
        [[ "$target" == x86_64-pc-windows-gnu || "$target" == x86_64-pc-windows-msvc ]] || exit 2
        name=mypeless-ios-helper.exe
        extension=zip ;;
    *) echo 'Unsupported helper build target' >&2; exit 2 ;;
esac
version="$(sed -n 's/^version = "\([0-9][0-9.]*\)"$/\1/p' "$manifest")"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
mkdir -p -- "$out"
out="$(cd -- "$out" && pwd)"
scratch="$(mktemp -d "$out/.helper-build.XXXXXXXX")"
trap 'rm -rf -- "$scratch"' EXIT
target_dir="${CARGO_TARGET_DIR:-$root/tools/mypeless-ios-helper/target}"
build_options=()
if [[ "$platform" != darwin-arm64 && ! -d "$(rustc --print target-libdir --target "$target")" ]]; then
    export RUSTC_BOOTSTRAP=1
    build_options+=(-Z build-std=std,panic_abort)
fi
if [[ "$target" == x86_64-pc-windows-gnu && "$(uname -s)" == Darwin ]]; then
    export CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER="${CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER:-$(command -v x86_64-w64-mingw32-gcc)}"
    : "${CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER:?Install the x86_64-w64-mingw32-gcc linker}"
fi
cargo build ${build_options[@]+"${build_options[@]}"} --locked --release --manifest-path "$manifest" --target "$target" --target-dir "$target_dir"
binary="$scratch/$name"
cp -- "$target_dir/$target/release/$name" "$binary"
chmod 0755 "$binary"

version_command=("$binary" --version)
host="$(uname -s):$(uname -m)"
foreign=1
case "$platform:$host" in
    darwin-arm64:Darwin:arm64|darwin-x64:Darwin:x86_64|windows-amd64:MINGW*:x86_64|windows-amd64:MSYS*:x86_64|windows-amd64:CYGWIN*:x86_64) foreign=0 ;;
    windows-amd64:*) version_command=("${IOS_HELPER_WINDOWS_RUNNER:-wine}" "$binary" --version) ;;
esac
architecture=$(LC_ALL=C file -b "$binary")
case "$platform:$architecture" in
    darwin-arm64:"Mach-O 64-bit executable arm64"*|darwin-x64:"Mach-O 64-bit executable x86_64"*|windows-amd64:"PE32+ executable"*x86-64*) printf '%s\n' "$architecture" ;;
    *) echo "Unexpected architecture for $platform: $architecture" >&2; exit 1 ;;
esac
if [[ "$platform" == darwin-* && "${IOS_HELPER_LOCAL_ONLY:-0}" != 1 ]]; then
    load_helper_signing_config
    [[ "${CODESIGN_IDENTITY:-}" != - ]] || { echo 'Refusing ad-hoc signing' >&2; exit 1; }
    release_only=0
    if [[ "$RELEASE_SIGN" == 1 || "$NOTARIZE" == 1 ]]; then
        release_only=1
    else
        echo 'Transition mode: signing with a Keychain Apple identity without notarization.' >&2
    fi
    if ! identity=$(resolve_helper_signing_identity "$release_only"); then
        echo 'No matching Apple signing identity in Keychain (Developer ID Application required in release mode).' >&2
        exit 1
    fi
    codesign --force --timestamp --options runtime --sign "$identity" "$binary"
    if [[ "$release_only" == 1 ]]; then
        verify_helper_signature "$binary" -R="$helper_developer_requirement"
    else
        verify_helper_signature "$binary"
    fi
    if [[ "$NOTARIZE" == 1 ]]; then
        : "${NOTARY_PROFILE:?Set a notarytool Keychain profile}"
        ditto -c -k --keepParent "$binary" "$scratch/notarize.zip"
        xcrun notarytool submit "$scratch/notarize.zip" --keychain-profile "$NOTARY_PROFILE" --wait --output-format json |
            python3 -c 'import json, sys; sys.exit(0 if json.load(sys.stdin).get("status") == "Accepted" else "Helper notarization was not accepted")'
        verify_helper_signature "$binary" -R="$helper_developer_requirement and notarized"
    fi
fi

if [[ "$foreign" == 1 && "${IOS_HELPER_SKIP_FOREIGN_EXEC:-0}" == 1 ]]; then
    echo "Skipping foreign --version execution for $platform after architecture verification." >&2
else
    "${version_command[@]}" | python3 -c '
import json, sys
result = json.load(sys.stdin)
if result != dict(helperVersion=sys.argv[1], protocolVersion=1):
    sys.exit("Unexpected helper version or protocol")
' "$version"
fi

asset="mypeless-ios-helper-$version-$platform.$extension"
case "$extension" in
    tar.gz) COPYFILE_DISABLE=1 tar -czf "$scratch/$asset" -C "$scratch" "$name" ;;
    zip) (cd "$scratch" && zip -q -X "$asset" "$name") ;;
esac
mv -- "$scratch/$asset" "$out/$asset"
printf '%s\n' "$out/$asset"
