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

if [[ "${ALLOW_UNNOTARIZED_RELEASE:-0}" == "1" ]]; then
    echo "WARNING: ALLOW_UNNOTARIZED_RELEASE=1 is set. Skipping Developer ID + notarization gatekeeper checks." >&2
    echo "WARNING: Users downloading from GitHub Releases will see macOS Gatekeeper double-trust prompts." >&2
    ./scripts/package-macos.sh
else
    RELEASE_SIGN=1 NOTARIZE=1 ./scripts/package-macos.sh
fi
REQUIRE_WIN_INSTALLER=1 ./scripts/build-windows.sh

android_apk=""
if [[ -d "${ANDROID_HOME:-$HOME/Library/Android/sdk}" ]]; then
    ./scripts/build-android.sh
    android_apk="build/android/mypeless-remote-${version}.apk"
fi

package_dir="build/darwin-${arch}"
dmg="$package_dir/mypeless-${version}-${arch}.dmg"
archive="$package_dir/mypeless-${version}-darwin-${arch}.tar.gz"
manifest="$package_dir/update-darwin-${arch}.json"

win_dir="build/windows-amd64"
win_setup="$win_dir/mypeless-setup-${version}-amd64.exe"
win_archive="$win_dir/mypeless-${version}-windows-amd64.tar.gz"
win_manifest="$win_dir/update-windows-amd64.json"
win_install_ps1="$win_dir/install.ps1"
win_exe="build/mypeless-win.exe"

for required in "$dmg" "$archive" "$manifest" "$win_setup" "$win_archive" "$win_manifest" "$win_install_ps1" "$win_exe"; do
    if [[ ! -f "$required" ]]; then
        echo "Error: missing release artifact: $required" >&2
        exit 1
    fi
done

# Verify speech-helper is present inside the update archive when built on macOS 26+ SDK.
if [[ -f "$package_dir/Mypeless.app/Contents/Helpers/mypeless-speech-helper" ]]; then
    if ! tar -tzf "$archive" | grep -q "Contents/Helpers/mypeless-speech-helper"; then
        echo "Error: $archive is missing Contents/Helpers/mypeless-speech-helper" >&2
        exit 1
    fi
fi

if [[ "${ALLOW_UNNOTARIZED_RELEASE:-0}" != "1" ]]; then
    app_authority=$(codesign -dvvv "$package_dir/Mypeless.app" 2>&1 | awk -F= '/^Authority=/{print $2; exit}')
    if [[ "$app_authority" != "Developer ID Application:"* ]]; then
        echo "Error: refusing to publish $dmg signed with \"$app_authority\" (expected Developer ID Application)." >&2
        exit 1
    fi
    xcrun stapler validate "$dmg"
    spctl -a -vv --type open "$dmg"
    spctl -a -vv "$package_dir/Mypeless.app"
fi

binary_assets=(
    "$dmg"
    "$archive"
    "$win_setup"
    "$win_archive"
    "$win_install_ps1"
    "$win_exe"
)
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

notes_file=$(mktemp)
trap 'rm -f "$notes_file"' EXIT
awk -v ver="$version" '
    $0 ~ "^## (\\[)?v?" ver "(\\]|$| )" { in_sec = 1; next }
    /^## / && in_sec { exit }
    in_sec { print }
' CHANGELOG.md > "$notes_file"
if [[ ! -s "$notes_file" ]]; then
    printf 'Mypeless %s\n' "$tag" > "$notes_file"
fi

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
