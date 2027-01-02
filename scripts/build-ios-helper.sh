#!/usr/bin/env bash
set -euo pipefail

root="$(cd -- "$(dirname -- "$0")/.." && pwd)"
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
cargo build --locked --release --manifest-path "$manifest" --target "$target" --target-dir "$target_dir"
binary="$scratch/$name"
cp -- "$target_dir/$target/release/$name" "$binary"
chmod 0755 "$binary"

version_command=("$binary" --version)
if [[ "$platform" == windows-amd64 && "$(uname -s)" != MINGW* && "$(uname -s)" != MSYS* && "$(uname -s)" != CYGWIN* ]]; then
    version_command=("${IOS_HELPER_WINDOWS_RUNNER:-wine}" "$binary" --version)
fi
if [[ "$platform" == darwin-* && "${IOS_HELPER_LOCAL_ONLY:-0}" != 1 ]]; then
    : "${CODESIGN_IDENTITY:?Set a Developer ID Application signing identity}"
    : "${NOTARY_PROFILE:?Set a notarytool Keychain profile}"
    [[ "$CODESIGN_IDENTITY" != - ]] || { echo 'Refusing ad-hoc signing' >&2; exit 1; }
    codesign --force --timestamp --options runtime --sign "$CODESIGN_IDENTITY" "$binary"
    codesign --verify --strict -R='anchor apple generic and certificate leaf[subject.OU] exists and certificate leaf[field.1.2.840.113635.100.6.1.13] exists' "$binary"
    ditto -c -k --keepParent "$binary" "$scratch/notarize.zip"
    xcrun notarytool submit "$scratch/notarize.zip" --keychain-profile "$NOTARY_PROFILE" --wait --output-format json |
        python3 -c 'import json, sys; sys.exit(0 if json.load(sys.stdin).get("status") == "Accepted" else "Helper notarization was not accepted")'
fi

"${version_command[@]}" | python3 -c '
import json, sys
result = json.load(sys.stdin)
if result != dict(helperVersion=sys.argv[1], protocolVersion=1):
    sys.exit("Unexpected helper version or protocol")
' "$version"

asset="mypeless-ios-helper-$version-$platform.$extension"
case "$extension" in
    tar.gz) COPYFILE_DISABLE=1 tar -czf "$scratch/$asset" -C "$scratch" "$name" ;;
    zip) (cd "$scratch" && zip -q -X "$asset" "$name") ;;
esac
mv -- "$scratch/$asset" "$out/$asset"
printf '%s\n' "$out/$asset"
