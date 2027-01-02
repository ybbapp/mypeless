#!/usr/bin/env bash
set -euo pipefail
umask 077

root="$(cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$root"
source "$root/scripts/ios-helper-signing.sh"
repo=ybbapp/mypeless
pointer=ios-helper-v1
version="$(sed -n 's/^version = "\([0-9][0-9.]*\)"$/\1/p' tools/mypeless-ios-helper/Cargo.toml)"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
tag="ios-helper-v$version"
[[ $# == 1 ]] || { echo 'Usage: release-ios-helper-github.sh <directory-with-all-three-archives>' >&2; exit 2; }
assets_dir="$(cd -- "$1" && pwd)"
branch="$(git symbolic-ref --short HEAD)"
case "$branch" in
    main|release/*) ;;
    *) echo 'Publish only from main or release/*' >&2; exit 1 ;;
esac
status="$(git status --porcelain --untracked-files=all)"
[[ -z "$(printf '%s\n' "$status" | sed '/^?? LESSONS\.md$/d')" ]] || { echo 'Publish only from a clean checkout' >&2; exit 1; }
load_helper_signing_config
commit="$(git rev-parse HEAD)"
[[ "$(git ls-remote "https://github.com/$repo.git" "refs/heads/$branch" | cut -f1)" == "$commit" ]] || {
    echo 'Push the release branch before publishing helper assets' >&2; exit 1;
}

scratch="$(mktemp -d)"
trap 'rm -rf -- "$scratch"' EXIT
targets=(darwin-arm64.tar.gz darwin-x64.tar.gz windows-amd64.zip)
archives=()
for target in "${targets[@]}"; do
    asset="mypeless-ios-helper-$version-$target"
    cp -- "$assets_dir/$asset" "$scratch/$asset"
    archives+=("$scratch/$asset")
    if [[ "$target" == darwin-* ]]; then
        binary="$scratch/mypeless-ios-helper"
        tar -xOf "$scratch/$asset" mypeless-ios-helper > "$binary"
        chmod 0755 "$binary"
        if [[ "$RELEASE_SIGN" == 1 || "$NOTARIZE" == 1 ]]; then
            verify_helper_signature "$binary" -R="$helper_developer_requirement and notarized"
        else
            verify_helper_signature "$binary"
        fi
    fi
done

manifest="$scratch/update-ios-helper.json"
CGO_ENABLED=0 go run scripts/sign-update-manifest.go -ios-helper \
    -version "$version" -tag "$tag" -helper-assets "$scratch" -manifest "$manifest" -config mygo.json
[[ -s "$manifest" ]] || { echo 'Helper manifest was not generated' >&2; exit 1; }

gh release create "$tag" "${archives[@]}" --repo "$repo" --target "$commit" \
    --draft --latest=false --title "iOS helper $version" --notes \
    'Immutable iOS helper binaries. MPL-2.0 sources: https://crates.io/crates/apple-codesign-quick/0.2.1 and https://crates.io/crates/macho-ac/0.2.0 (versions locked in Cargo.lock).'
gh release edit "$tag" --repo "$repo" --draft=false --latest=false

if gh release view "$pointer" --repo "$repo" >/dev/null 2>&1; then
    gh release edit "$pointer" --repo "$repo" --latest=false
    gh release upload "$pointer" "$manifest" --repo "$repo" --clobber
else
    gh release create "$pointer" "$manifest" --repo "$repo" --target "$commit" \
        --latest=false --title 'iOS helper update channel' --notes 'Signed update manifest for protocol v1.'
fi
