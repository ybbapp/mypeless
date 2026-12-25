#!/bin/bash
set -euo pipefail

# Build macOS (signed) + Windows (NSIS Setup + signed auto-update) artifacts and
# publish them to GitHub Releases. Uploads binaries/installers/archives/deltas
# first and update-<target>.json manifests LAST so live clients never read a
# manifest whose archive URL is not yet available.
cd "$(dirname "$0")/.."

if ! command -v gh >/dev/null 2>&1; then
    echo "Error: gh CLI is required for GitHub Releases publishing." >&2
    exit 1
fi

version=$(plutil -extract version raw mygo.json)
arch=$(go env GOHOSTARCH)
tag="v${version}"

# The packager resolves the local identity and enforces explicit notarization.
ALLOW_ADHOC_SIGN=0 ./scripts/package-macos.sh
REQUIRE_WIN_INSTALLER=1 ./scripts/build-windows.sh

if [[ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
    updater_key_file="${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/update-keys/mygo-update.key"
    if [[ -f "$updater_key_file" ]]; then
        MYGO_UPDATER_PRIVATE_KEY=$(tr -d '[:space:]' < "$updater_key_file")
        export MYGO_UPDATER_PRIVATE_KEY
    fi
fi

android_apk=""
android_manifest=""
if [[ -d "${ANDROID_HOME:-$HOME/Library/Android/sdk}" ]]; then
    ./scripts/build-android.sh
    android_apk="build/android/mypeless-remote-${version}.apk"
fi

package_dir="build/darwin-${arch}"
zip="$package_dir/mypeless-${version}-${arch}.zip"
dmg="$package_dir/mypeless-${version}-${arch}.dmg"
archive="$package_dir/mypeless-${version}-darwin-${arch}.tar.gz"
manifest="$package_dir/update-darwin-${arch}.json"

win_dir="build/windows-amd64"
win_setup="$win_dir/mypeless-setup-${version}-amd64.exe"
win_archive="$win_dir/mypeless-${version}-windows-amd64.tar.gz"
win_manifest="$win_dir/update-windows-amd64.json"
win_install_ps1="$win_dir/install.ps1"
win_exe="build/mypeless-win.exe"

for required in "$zip" "$archive" "$manifest" "$win_setup" "$win_archive" "$win_manifest" "$win_install_ps1" "$win_exe"; do
    if [[ ! -f "$required" ]]; then
        echo "Error: missing release artifact: $required" >&2
        exit 1
    fi
done

notes_file=$(mktemp)
changelog_notes=$(mktemp)
trap 'rm -f "$notes_file" "$changelog_notes"' EXIT
awk -v ver="$version" '
    $0 ~ "^## (\\[)?v?" ver "(\\]|$| )" { in_sec = 1; next }
    /^## / && in_sec { exit }
    in_sec { print }
' CHANGELOG.md > "$changelog_notes"

if [[ -n "$android_apk" && -f "$android_apk" ]]; then
    if [[ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
        echo "Error: MYGO_UPDATER_PRIVATE_KEY is required to sign Android update manifest." >&2
        exit 1
    fi
    repo=$(plutil -extract updates.github raw mygo.json)
    apk_name=$(basename "$android_apk")
    android_manifest="build/android/update-android-arm64.json"
    android_url="https://github.com/${repo}/releases/download/${tag}/${apk_name}"
    sign_args=(
        -android
        -manifest "$android_manifest"
        -apk "$android_apk"
        -config mygo.json
        -mobile-config cmd/mobile/mygo.json
        -url "$android_url"
        -target android-arm64
        -attach-manifest "$manifest"
    )
    if [[ -s "$changelog_notes" ]]; then
        sign_args+=(-notes-file "$changelog_notes")
    fi
    go run scripts/sign-update-manifest.go "${sign_args[@]}"
fi

# Verify speech-helper is present inside the update archive when built on macOS 26+ SDK.
if [[ -f "$package_dir/Mypeless.app/Contents/Helpers/mypeless-speech-helper" ]]; then
    if ! tar -tzf "$archive" | grep -q "Contents/Helpers/mypeless-speech-helper"; then
        echo "Error: $archive is missing Contents/Helpers/mypeless-speech-helper" >&2
        exit 1
    fi
fi

if [[ "${NOTARIZE:-0}" == "1" || "${RELEASE_SIGN:-0}" == "1" ]]; then
    app_authority=$(codesign -dvvv "$package_dir/Mypeless.app" 2>&1 | awk -F= '/^Authority=/{print $2; exit}')
    if [[ "$app_authority" != "Developer ID Application:"* ]]; then
        echo "Error: refusing to publish $zip signed with \"$app_authority\" (expected Developer ID Application)." >&2
        exit 1
    fi
    xcrun stapler validate "$package_dir/Mypeless.app"
    spctl -a -vv "$package_dir/Mypeless.app"
    if [[ -f "$dmg" ]]; then
        xcrun stapler validate "$dmg"
        spctl -a -vv --type open "$dmg"
    fi
fi

binary_assets=(
    "$zip"
    "$archive"
    "$win_setup"
    "$win_archive"
    "$win_install_ps1"
    "$win_exe"
)
if [[ -f "$dmg" ]]; then
    binary_assets+=("$dmg")
fi
if [[ -n "$android_apk" && -f "$android_apk" ]]; then
    binary_assets+=("$android_apk")
fi
shopt -s nullglob
for delta in "$package_dir"/*.delta "$win_dir"/*.delta; do
    binary_assets+=("$delta")
done
shopt -u nullglob
if [[ -f "build/SHA256SUMS" ]]; then
    binary_assets+=("build/SHA256SUMS")
fi

manifest_assets=(
    "$manifest"
    "$win_manifest"
)
if [[ -n "$android_manifest" && -f "$android_manifest" ]]; then
    manifest_assets+=("$android_manifest")
fi

{
    printf '### macOS 安装\n\n'
    printf '下载 `%s` 后解压，将 `Mypeless.app` 拖入「应用程序」。\n\n' "$(basename "$zip")"
    if [[ -s "$changelog_notes" ]]; then
        cat "$changelog_notes"
    else
        printf 'Mypeless %s\n' "$tag"
    fi
} > "$notes_file"

if gh release view "$tag" >/dev/null 2>&1; then
    echo "Updating existing release $tag (uploading binaries first, manifests last)..."
    gh release upload "$tag" "${binary_assets[@]}" --clobber
    gh release upload "$tag" "${manifest_assets[@]}" --clobber
else
    echo "Creating draft release $tag (uploading binaries first, manifests last)..."
    gh release create "$tag" "${binary_assets[@]}" \
        --title "Mypeless ${tag}" \
        --notes-file "$notes_file" \
        --draft
    gh release upload "$tag" "${manifest_assets[@]}" --clobber
    gh release edit "$tag" --draft=false --latest
fi

echo "Published GitHub Release: $tag"
gh release view "$tag" --json tagName,url,assets -q '{tag: .tagName, url: .url, assets: [.assets[].name]}'
