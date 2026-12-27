#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
export CGO_ENABLED=0

version=$(awk -F'"' '/"version"[[:space:]]*:/ { print $4; exit }' mygo.json)
if [[ -z "$version" ]]; then
    echo "Error: failed to read version from mygo.json" >&2
    exit 1
fi
# shellcheck source=scripts/build-env.sh
source scripts/build-env.sh "$version"

if [[ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
    updater_key_file="${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/update-keys/mygo-update.key"
    if [[ -f "$updater_key_file" ]]; then
        MYGO_UPDATER_PRIVATE_KEY="$(cat "$updater_key_file")"
        export MYGO_UPDATER_PRIVATE_KEY
    fi
fi

make ime-build IME_NO_ASSOC=1 IME_DIST="$PWD/build/ime-windows"
# MyGo includes platform resources in the installer and update archive.
ime_dir=cmd/mypeless-win/resources/windows/ime
mkdir -p "$(dirname "$ime_dir")"
mkdir "$ime_dir"
trap 'rm -f "$ime_dir"/{readings.tsv,NOTICE,LICENSE,CHANGES,lock.json,domains-manifest.json,wanxiang-lock.json}; rmdir "$ime_dir"' EXIT
cp build/ime-windows/{readings.tsv,NOTICE,LICENSE,CHANGES,lock.json,domains-manifest.json,wanxiang-lock.json} "$ime_dir"/
go tool mygo build -platform windows/amd64 -version "$version" ./cmd/mypeless-win

win_dir="build/windows-amd64"
win_exe="$win_dir/Mypeless.exe"
win_setup="$win_dir/mypeless-setup-${version}-amd64.exe"
win_archive="$win_dir/mypeless-${version}-windows-amd64.tar.gz"
win_manifest="$win_dir/update-windows-amd64.json"
win_install_ps1="$win_dir/install.ps1"

if [[ ! -f "$win_exe" ]]; then
    echo "Error: missing Windows executable: $win_exe" >&2
    exit 1
fi

# Preserve standalone portable executable path for direct downloads/callers.
cp "$win_exe" build/mypeless-win.exe
mkdir -p build/ime
cp "$ime_dir"/* build/ime/

if [[ "${REQUIRE_WIN_INSTALLER:-0}" == "1" && ! -f "$win_setup" ]]; then
    echo "Error: missing Windows NSIS setup installer: $win_setup (install makensis)" >&2
    exit 1
fi

if [[ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
    for required in "$win_archive" "$win_manifest"; do
        if [[ ! -f "$required" ]]; then
            echo "Error: missing Windows update artifact: $required" >&2
            exit 1
        fi
    done
fi

ls -lh "$win_exe" "$win_setup" "$win_archive" "$win_manifest" "$win_install_ps1" build/mypeless-win.exe 2>/dev/null || true
