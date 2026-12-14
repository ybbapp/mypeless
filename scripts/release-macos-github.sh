#!/bin/bash
set -euo pipefail

# Build macOS (signed) + Windows artifacts and publish them to GitHub Releases.
# Uploads archives/installers first and update-darwin-<arch>.json LAST so live
# clients never read a manifest whose archive URL is not yet available.
cd "$(dirname "$0")/.."

if ! command -v gh >/dev/null 2>&1; then
    echo "Error: gh CLI is required for GitHub Releases publishing." >&2
    exit 1
fi

version=$(plutil -extract version raw mygo.json)
arch=$(go env GOHOSTARCH)
tag="v${version}"

./scripts/package-macos.sh
./scripts/build-windows.sh

package_dir="build/darwin-${arch}"
dmg="$package_dir/mypeless-${version}-${arch}.dmg"
archive="$package_dir/mypeless-${version}-darwin-${arch}.tar.gz"
manifest="$package_dir/update-darwin-${arch}.json"
win_exe="build/mypeless-win.exe"

for required in "$dmg" "$archive" "$manifest" "$win_exe"; do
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
    echo "Updating existing release $tag (uploading binaries first, manifest last)..."
    gh release upload "$tag" "$dmg" "$archive" "$win_exe" --clobber
    gh release upload "$tag" "$manifest" --clobber
else
    echo "Creating draft release $tag (uploading binaries first, manifest last)..."
    gh release create "$tag" "$dmg" "$archive" "$win_exe" \
        --title "Mypeless ${tag}" \
        --notes-file "$notes_file" \
        --draft
    gh release upload "$tag" "$manifest" --clobber
    gh release edit "$tag" --draft=false --latest
fi

echo "Published GitHub Release: $tag"
gh release view "$tag" --json tagName,url,assets -q '{tag: .tagName, url: .url, assets: [.assets[].name]}'
