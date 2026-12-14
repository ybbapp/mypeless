#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")/.."
export CGO_ENABLED=0

load_local_codesign_config() {
    if [[ -n "${CODESIGN_IDENTITY:-}" ]]; then
        return 0
    fi
    local cfg val
    for cfg in ".codesign.local" "${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/codesign.env"; do
        if [[ -f "$cfg" ]]; then
            val=$(awk -F= '/^[[:space:]]*(export[[:space:]]+)?CODESIGN_IDENTITY[[:space:]]*=/{
                sub(/^[^=]*=/, "")
                gsub(/^[[:space:]]*["'\'']?|["'\'']?[[:space:]]*$/, "")
                print
                exit
            }' "$cfg")
            if [[ -n "$val" ]]; then
                CODESIGN_IDENTITY="$val"
                return 0
            fi
        fi
    done
}

resolve_codesign_identity() {
    load_local_codesign_config
    if [[ -n "${CODESIGN_IDENTITY:-}" ]]; then
        printf '%s' "$CODESIGN_IDENTITY"
        return 0
    fi
    local identities
    identities=$(security find-identity -v -p codesigning 2>/dev/null || true)
    local pattern hash
    for pattern in '"Developer ID Application:' '"Apple Development:' '"Mac Developer:'; do
        hash=$(printf '%s\n' "$identities" | awk -v pat="$pattern" '
            /^[[:space:]]*[0-9]+\)[[:space:]]+[0-9A-Fa-f]{40}[[:space:]]+"/ && index($0, pat) {
                print $2
                exit
            }
        ')
        if [[ -n "$hash" ]]; then
            printf '%s' "$hash"
            return 0
        fi
    done
    return 1
}

version=$(plutil -extract version raw mygo.json)
arch=$(go env GOHOSTARCH)

if [[ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
    updater_key_file="${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/update-keys/mygo-update.key"
    if [[ -f "$updater_key_file" ]]; then
        MYGO_UPDATER_PRIVATE_KEY="$(cat "$updater_key_file")"
        export MYGO_UPDATER_PRIVATE_KEY
    fi
fi

sign_identity=""
if [[ "${ALLOW_ADHOC_SIGN:-0}" == "1" && ( -z "${CODESIGN_IDENTITY:-}" || "${CODESIGN_IDENTITY:-}" == "-" ) ]]; then
    sign_identity="-"
else
    if ! sign_identity=$(resolve_codesign_identity); then
        printf 'Error: no Apple codesigning identity (Developer ID / Apple Development) found in Keychain (ad-hoc and self-signed fallback are disabled).\n' >&2
        printf 'Build on a machine with an Apple signing certificate, set CODESIGN_IDENTITY, or save it in ~/.config/mypeless/codesign.env (set ALLOW_ADHOC_SIGN=1 only for throwaway CI builds).\n' >&2
        exit 1
    fi
    if [[ "$sign_identity" == "-" ]]; then
        printf 'Error: ad-hoc signing ("-") is forbidden by default; set a real CODESIGN_IDENTITY or ALLOW_ADHOC_SIGN=1.\n' >&2
        exit 1
    fi
fi

if [[ "$sign_identity" == "-" ]]; then
    go tool mygo build
else
    printf 'Signing with identity: %s\n' "$sign_identity"
    go tool mygo build -sign "$sign_identity"
fi

package_dir="build/darwin-${arch}"
app="$package_dir/Mypeless.app"
dmg="$package_dir/mypeless-${version}-${arch}.dmg"
plist="$app/Contents/Info.plist"
executable="$app/Contents/MacOS/$(plutil -extract CFBundleExecutable raw "$plist")"

sdk=$(xcrun --sdk macosx --show-sdk-version 2>/dev/null || true)
if command -v swiftc >/dev/null && [[ ${sdk%%.*} =~ ^[0-9]+$ ]] && (( ${sdk%%.*} >= 26 )); then
    helper="$app/Contents/Helpers/mypeless-speech-helper"
    mkdir -p "$(dirname "$helper")"
    swiftc -O -target "$(uname -m)-apple-macos13.0" internal/stt/speechhelper/main.swift -o "$helper"
    sign_flags=(--force --sign "$sign_identity")
    if [[ "$sign_identity" != "-" ]]; then
        sign_flags+=(--options runtime --timestamp)
    fi
    codesign "${sign_flags[@]}" "$helper"
    codesign "${sign_flags[@]}" --entitlements entitlements.plist "$app"
    stage=$(mktemp -d)
    trap 'rm -rf "$stage"' EXIT
    ditto "$app" "$stage/Mypeless.app"
    ln -s /Applications "$stage/Applications"
    hdiutil create -ov -format UDZO -volname Mypeless -srcfolder "$stage" "$dmg"
    if [[ "$sign_identity" != "-" ]]; then
        codesign --force --timestamp --sign "$sign_identity" "$dmg"
    fi
    update_archive="$package_dir/mypeless-${version}-darwin-${arch}.tar.gz"
    update_manifest="$package_dir/update-darwin-${arch}.json"
    if [[ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" && -f "$update_manifest" ]]; then
        COPYFILE_DISABLE=1 tar -C "$package_dir" -czf "$update_archive" Mypeless.app
        go run scripts/sign-update-manifest.go "$update_manifest" "$update_archive" mygo.json
    fi
fi
codesign --verify --deep --strict --verbose=2 "$app"
sign_info=$(codesign -dvvv "$app" 2>&1)
if [[ "${ALLOW_ADHOC_SIGN:-0}" != "1" ]]; then
    if printf '%s\n' "$sign_info" | grep -q "Signature=adhoc"; then
        printf 'Error: %s ended up ad-hoc signed, which is forbidden.\n' "$app" >&2
        exit 1
    fi
fi
authority=$(printf '%s\n' "$sign_info" | awk -F= '/^Authority=/{print $2; exit}')
if [[ -n "$authority" ]]; then
    printf 'Authority = %s\n' "$authority"
    if [[ "$authority" != "Developer ID Application:"* ]]; then
        printf 'Note: signed with a local/development certificate; suitable for local installs, not notarized public distribution.\n'
    fi
fi
codesign -dr - "$app" 2>&1
if ! codesign -d --entitlements - --xml "$app" 2>/dev/null | grep -q "com.apple.security.device.audio-input"; then
    printf 'Missing com.apple.security.device.audio-input entitlement on %s\n' "$app" >&2
    exit 1
fi
hdiutil verify "$dmg"

for key in CFBundleShortVersionString CFBundleVersion; do
    actual=$(plutil -extract "$key" raw "$plist")
    if [[ "$actual" != "$version" ]]; then
        printf '%s is %s, expected %s\n' "$key" "$actual" "$version" >&2
        exit 1
    fi
    printf '%s = %s\n' "$key" "$actual"
done
for key in NSMicrophoneUsageDescription NSSpeechRecognitionUsageDescription; do
    description=$(plutil -extract "$key" raw "$plist")
    if [[ -z "$description" ]]; then
        printf '%s is empty\n' "$key" >&2
        exit 1
    fi
    printf '%s = %s\n' "$key" "$description"
done

go version -m "$executable" | awk '
    $1 == "build" && $2 == "CGO_ENABLED=0" { found = 1; print }
    END { if (!found) { print "Expected a CGO_ENABLED=0 binary" > "/dev/stderr"; exit 1 } }
'
otool -L "$executable" | awk '
    { print }
    NR > 1 && $1 !~ /^\/(usr\/lib\/|System\/Library\/)/ { unexpected = 1 }
    END { if (unexpected) { print "Unexpected non-system dynamic library" > "/dev/stderr"; exit 1 } }
'

app_bytes=$(find "$app" -type f -exec stat -f '%z' {} + | awk '{ total += $1 } END { printf "%.0f", total }')
printf '%s: %s bytes\n' "$app" "$app_bytes"
stat -f '%N: %z bytes' "$dmg" "$executable"
