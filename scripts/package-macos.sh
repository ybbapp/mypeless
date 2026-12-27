#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")/.."
export CGO_ENABLED=0
CHANNEL="${CHANNEL:-stable}"
case "$CHANNEL" in
    stable) ;;
    beta)
        if [[ "${ALLOW_ADHOC_SIGN:-0}" == 1 ]]; then
            echo 'Beta requires a Keychain signing identity.' >&2
            exit 1
        fi
        unset MYGO_UPDATER_PRIVATE_KEY
        ;;
    *) echo "Unknown channel: $CHANNEL" >&2; exit 1 ;;
esac

read_env_var_from_file() {
    local cfg="$1" key="$2"
    awk -v k="$key" '
        /^[[:space:]]*#/ || /^[[:space:]]*$/ { next }
        {
            line = $0
            sub(/^[[:space:]]*(export[[:space:]]+)?/, "", line)
            if (index(line, k "=") == 1) {
                val = substr(line, length(k) + 2)
                gsub(/^[[:space:]]*["'\'']?|["'\'']?[[:space:]]*$/, "", val)
                print val
                exit
            }
        }
    ' "$cfg"
}

load_local_codesign_config() {
    local cfg key val
    for cfg in ".codesign.local" "${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/codesign.env"; do
        [[ -f "$cfg" ]] || continue
        for key in CODESIGN_IDENTITY NOTARY_PROFILE RELEASE_SIGN NOTARIZE; do
            if [[ -z "${!key:-}" ]]; then
                val=$(read_env_var_from_file "$cfg" "$key")
                if [[ -n "$val" ]]; then
                    printf -v "$key" '%s' "$val"
                fi
            fi
        done
    done
}

resolve_codesign_identity() {
    local release_only="${1:-0}"
    if [[ -n "${CODESIGN_IDENTITY:-}" ]]; then
        printf '%s' "$CODESIGN_IDENTITY"
        return 0
    fi
    local identities patterns pattern hash
    identities=$(security find-identity -v -p codesigning 2>/dev/null || true)
    if [[ "$release_only" == "1" ]]; then
        patterns=('"Developer ID Application:')
    else
        patterns=('"Developer ID Application:' '"Apple Development:' '"Mac Developer:')
    fi
    for pattern in "${patterns[@]}"; do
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

is_developer_id_identity() {
    local id="$1"
    if [[ "$id" == "Developer ID Application:"* ]]; then
        return 0
    fi
    local identities
    identities=$(security find-identity -v -p codesigning 2>/dev/null || true)
    printf '%s\n' "$identities" | awk -v id="$id" '
        /^[[:space:]]*[0-9]+\)[[:space:]]+[0-9A-Fa-f]{40}[[:space:]]+"Developer ID Application:/ {
            if ($2 == id || index($0, "\"" id "\"") > 0) {
                found = 1
                exit
            }
        }
        END { exit(found ? 0 : 1) }
    '
}

print_developer_id_guidance() {
    cat >&2 <<'EOF'
To distribute macOS builds without Gatekeeper double-trust prompts:
  1. Sign in to https://developer.apple.com/account/resources/certificates/list
  2. Create a "Developer ID Application" certificate (requires Apple Developer Program membership)
     and install it in your login Keychain.
  3. Optionally set CODESIGN_IDENTITY="<SHA-1>" in ~/.config/mypeless/codesign.env or .codesign.local
     (never commit signing identities or credentials to git).
  4. For notarization, store an App Store Connect / Apple ID profile:
       xcrun notarytool store-credentials "mypeless-notary" \
         --apple-id "<apple-id>" --team-id "<team-id>" --password "<app-specific-password>"
     and set NOTARY_PROFILE="mypeless-notary".
EOF
}

load_local_codesign_config
NOTARIZE="${NOTARIZE:-0}"
RELEASE_SIGN="${RELEASE_SIGN:-0}"
BUILD_DMG="${BUILD_DMG:-0}"
case "$BUILD_DMG" in
    0|1) ;;
    *)
        printf 'Error: invalid BUILD_DMG="%s" (expected 0 or 1).\n' "$BUILD_DMG" >&2
        exit 1
        ;;
esac
if [[ "$NOTARIZE" == "1" || "$RELEASE_SIGN" == "1" ]]; then
    NOTARIZE=1
    RELEASE_SIGN=1
fi

version=$(plutil -extract version raw mygo.json)
# shellcheck source=scripts/build-env.sh
source scripts/build-env.sh "$version"
arch=$(go env GOHOSTARCH)

if [[ "$CHANNEL" == stable && -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
    updater_key_file="${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/update-keys/mygo-update.key"
    if [[ -f "$updater_key_file" ]]; then
        MYGO_UPDATER_PRIVATE_KEY="$(cat "$updater_key_file")"
        export MYGO_UPDATER_PRIVATE_KEY
    fi
fi

if [[ "$RELEASE_SIGN" == "1" && "${ALLOW_ADHOC_SIGN:-0}" == "1" ]]; then
    printf 'Error: ALLOW_ADHOC_SIGN=1 cannot be used when RELEASE_SIGN=1 or NOTARIZE=1.\n' >&2
    exit 1
fi

sign_identity=""
if [[ "${ALLOW_ADHOC_SIGN:-0}" == "1" && ( -z "${CODESIGN_IDENTITY:-}" || "${CODESIGN_IDENTITY:-}" == "-" ) ]]; then
    sign_identity="-"
else
    if ! sign_identity=$(resolve_codesign_identity "$RELEASE_SIGN"); then
        if [[ "$RELEASE_SIGN" == "1" ]]; then
            printf 'Error: RELEASE_SIGN=1 / NOTARIZE=1 requires a "Developer ID Application:" certificate in Keychain.\n' >&2
            print_developer_id_guidance
        else
            printf 'Error: no Apple codesigning identity (Developer ID / Apple Development) found in Keychain (ad-hoc and self-signed fallback are disabled).\n' >&2
            printf 'Build on a machine with an Apple signing certificate, set CODESIGN_IDENTITY, or save it in ~/.config/mypeless/codesign.env (set ALLOW_ADHOC_SIGN=1 only for throwaway CI builds).\n' >&2
        fi
        exit 1
    fi
    if [[ "$sign_identity" == "-" ]]; then
        printf 'Error: ad-hoc signing ("-") is forbidden by default; set a real CODESIGN_IDENTITY or ALLOW_ADHOC_SIGN=1.\n' >&2
        exit 1
    fi
    if [[ "$RELEASE_SIGN" == "1" ]] && ! is_developer_id_identity "$sign_identity"; then
        printf 'Error: resolved signing identity "%s" is not a "Developer ID Application:" certificate (required by RELEASE_SIGN=1 / NOTARIZE=1).\n' "$sign_identity" >&2
        print_developer_id_guidance
        exit 1
    fi
fi

if [[ "$NOTARIZE" == "1" && -z "${NOTARY_PROFILE:-}" ]]; then
    printf 'Error: NOTARIZE=1 requires NOTARY_PROFILE to be set (via env, .codesign.local, or ~/.config/mypeless/codesign.env).\n' >&2
    print_developer_id_guidance
    exit 1
fi

beta_dir=""
stage=""
notary_log=""
cleanup() {
    if [[ -n "$beta_dir" ]]; then rm -rf "$beta_dir"; fi
    [[ -n "$stage" ]] && rm -rf "$stage"
    if [[ -n "$notary_log" ]]; then rm -f "$notary_log"; fi
}
trap cleanup EXIT

app_name=Mypeless
slug=mypeless
package_dir="build/darwin-${arch}"
if [[ "$CHANNEL" == beta ]]; then
    app_name="Mypeless Beta"
    slug=mypeless-beta
    bundle_id=dev.ybbapp.mypeless.beta
    package_dir="${package_dir}-beta"
    beta_dir=$(mktemp -d)
    # MyGo discovers mygo.json from its working directory and appends darwin-$arch to out.
    cp *.go go.mod go.sum entitlements.plist mygo.json "$beta_dir/"
    rsync -a --exclude '/internal/mobileapp' internal icon "$beta_dir/"
    (
        cd "$beta_dir"
        plutil -replace name -string "$app_name" mygo.json
        plutil -replace identifier -string "$bundle_id" mygo.json
        plutil -replace slug -string "$slug" mygo.json
        plutil -remove updates mygo.json
        plutil -convert json mygo.json
        pkg=github.com/ybbapp/mypeless/internal/buildinfo
        MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-X $pkg.Channel=beta -X $pkg.StreamURL=https://mypeless-beta.ybbapp.com"
        MYGO_LDFLAGS+=" -X $pkg.BundleID=$bundle_id -X '$pkg.AppName=$app_name'"
        MYGO_LDFLAGS+=" -X '$pkg.DataDirName=$app_name' -X $pkg.ProfileDirName=.mypeless-beta"
        export MYGO_LDFLAGS
        go tool mygo build -sign "$sign_identity"
    )
    built="$beta_dir/build/darwin-$arch/$app_name.app"
    [[ $(plutil -extract CFBundleIdentifier raw "$built/Contents/Info.plist") == "$bundle_id" ]]
    mkdir -p "$package_dir"
    rm -rf "$package_dir/$app_name.app"
    mv "$built" "$package_dir/"
elif [[ "$sign_identity" == "-" ]]; then
    go tool mygo build
else
    printf 'Signing with identity: %s\n' "$sign_identity"
    go tool mygo build -sign "$sign_identity"
fi

app="$package_dir/$app_name.app"
zip="$package_dir/$slug-${version}-${arch}.zip"
dmg="$package_dir/$slug-${version}-${arch}.dmg"
plist="$app/Contents/Info.plist"
executable="$app/Contents/MacOS/$(plutil -extract CFBundleExecutable raw "$plist")"

sign_flags=(--force --sign "$sign_identity")
if [[ "$sign_identity" != "-" ]]; then
    sign_flags+=(--options runtime --timestamp)
fi

sdk=$(xcrun --sdk macosx --show-sdk-version 2>/dev/null || true)
if command -v swiftc >/dev/null && [[ ${sdk%%.*} =~ ^[0-9]+$ ]] && (( ${sdk%%.*} >= 26 )); then
    helper="$app/Contents/Helpers/mypeless-speech-helper"
    mkdir -p "$(dirname "$helper")"
    swiftc -O -target "$(uname -m)-apple-macos13.0" internal/stt/speechhelper/main.swift -o "$helper"
    codesign "${sign_flags[@]}" "$helper"
fi

# Always re-sign the app (with hardened runtime + timestamp when non-ad-hoc).
if make ime-build IME_NO_ASSOC=1 IME_DIST="$PWD/build/ime-macos"; then
    mkdir -p "$app/Contents/Resources/ime"
    cp build/ime-macos/{readings.tsv,NOTICE,LICENSE,CHANGES,lock.json,domains-manifest.json,wanxiang-lock.json} "$app/Contents/Resources/ime/"
elif [[ "$RELEASE_SIGN" == 1 || "$NOTARIZE" == 1 ]]; then
    exit 1
else
    echo 'Personal pinyin unavailable. Run make ime-build before packaging.' >&2
fi

# Optionally build + sign a DMG from the freshly signed app when BUILD_DMG=1.
codesign "${sign_flags[@]}" --entitlements entitlements.plist "$app"
stage=$(mktemp -d)
if [[ "$BUILD_DMG" == "1" ]]; then
    ditto "$app" "$stage/$app_name.app"
    ln -s /Applications "$stage/Applications"
    rm -f "$dmg"
    hdiutil create -ov -format UDZO -volname "$app_name" -srcfolder "$stage" "$dmg"
    if [[ "$sign_identity" != "-" ]]; then
        codesign --force --timestamp --sign "$sign_identity" "$dmg"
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
    if [[ "$RELEASE_SIGN" == "1" && "$authority" != "Developer ID Application:"* ]]; then
        printf 'Error: %s was signed with "%s", but RELEASE_SIGN=1 / NOTARIZE=1 requires "Developer ID Application:".\n' "$app" "$authority" >&2
        print_developer_id_guidance
        exit 1
    fi
    if [[ "$authority" != "Developer ID Application:"* ]]; then
        printf 'Note: 本地开发签名用于本机开发，对外分发需 Developer ID + NOTARIZE=1 才能免 Gatekeeper 双重信任。\n'
        printf 'Note: signed with a local/development certificate; suitable for local development only, not notarized public distribution.\n'
    fi
elif [[ "$RELEASE_SIGN" == "1" ]]; then
    printf 'Error: %s has no signing Authority, but RELEASE_SIGN=1 / NOTARIZE=1 requires "Developer ID Application:".\n' "$app" >&2
    exit 1
fi
codesign -dr - "$app" 2>&1
if ! codesign -d --entitlements - --xml "$app" 2>/dev/null | grep -q "com.apple.security.device.audio-input"; then
    printf 'Missing com.apple.security.device.audio-input entitlement on %s\n' "$app" >&2
    exit 1
fi
if [[ "$BUILD_DMG" == "1" ]]; then
    hdiutil verify "$dmg"
fi

if [[ "$sign_identity" != "-" ]]; then
    spctl_app_out=$(spctl -a -vv "$app" 2>&1 || true)
    spctl_dmg_out=""
    if [[ "$BUILD_DMG" == "1" ]]; then
        spctl_dmg_out=$(spctl -a -vv --type open "$dmg" 2>&1 || true)
    fi
    if printf '%s\n%s\n' "$spctl_app_out" "$spctl_dmg_out" | grep -qiE 'CSSMERR_TP_CERT_REVOKED|revoked'; then
        if [[ "$RELEASE_SIGN" == "1" ]]; then
            printf 'Error: signing certificate is revoked (CSSMERR_TP_CERT_REVOKED):\n%s\n%s\n' "$spctl_app_out" "$spctl_dmg_out" >&2
            exit 1
        fi
        printf 'Warning: spctl reported a revoked certificate (CSSMERR_TP_CERT_REVOKED); renew or clean up old certificates in Keychain Access.\n' >&2
    fi
fi

if [[ "$NOTARIZE" == "1" ]]; then
    if [[ "$BUILD_DMG" == "1" ]]; then
        notary_target="$dmg"
    else
        notary_target="$stage/$slug-${version}-${arch}-notarize.zip"
        ditto -c -k --sequesterRsrc --keepParent "$app" "$notary_target"
    fi
    printf 'Submitting %s for notarization (profile: %s)...\n' "$notary_target" "$NOTARY_PROFILE"
    notary_log=$(mktemp)
    if ! xcrun notarytool submit "$notary_target" --keychain-profile "$NOTARY_PROFILE" --wait 2>&1 | tee "$notary_log"; then
        sub_id=$(awk '/^[[:space:]]*id:[[:space:]]*/{print $2; exit}' "$notary_log")
        printf 'Error: notarization failed for %s.\n' "$notary_target" >&2
        if [[ -n "$sub_id" ]]; then
            printf 'Inspect the notarization log with:\n  xcrun notarytool log %s --keychain-profile "%s"\n' "$sub_id" "$NOTARY_PROFILE" >&2
        else
            printf 'Inspect recent submissions with:\n  xcrun notarytool history --keychain-profile "%s"\n' "$NOTARY_PROFILE" >&2
        fi
        exit 1
    fi
    if grep -qE '^[[:space:]]*status:[[:space:]]*(Invalid|Rejected)' "$notary_log"; then
        sub_id=$(awk '/^[[:space:]]*id:[[:space:]]*/{print $2; exit}' "$notary_log")
        printf 'Error: notarization did not succeed (status Invalid/Rejected).\n' >&2
        if [[ -n "$sub_id" ]]; then
            printf 'Inspect the notarization log with:\n  xcrun notarytool log %s --keychain-profile "%s"\n' "$sub_id" "$NOTARY_PROFILE" >&2
        fi
        exit 1
    fi
    # The submitted archive contains this exact signed app. Attach its ticket
    # before creating the final standalone archives for offline installation.
    xcrun stapler staple "$app"
    xcrun stapler validate "$app"
    if [[ "$BUILD_DMG" == "1" ]]; then
        xcrun stapler staple "$dmg"
        xcrun stapler validate "$dmg"
        spctl -a -vv --type open "$dmg"
    fi
    spctl -a -vv "$app"
fi

for key in CFBundleShortVersionString CFBundleVersion; do
    actual=$(plutil -extract "$key" raw "$plist")
    if [[ "$actual" != "$version" ]]; then
        printf '%s is %s, expected %s\n' "$key" "$actual" "$version" >&2
        exit 1
    fi
    printf '%s = %s\n' "$key" "$actual"
done
for key in NSLocalNetworkUsageDescription NSMicrophoneUsageDescription NSSpeechRecognitionUsageDescription; do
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

update_archive="$package_dir/mypeless-${version}-darwin-${arch}.tar.gz"
update_manifest="$package_dir/update-darwin-${arch}.json"
if [[ "$CHANNEL" == stable && -n "${MYGO_UPDATER_PRIVATE_KEY:-}" && -f "$update_manifest" ]]; then
    COPYFILE_DISABLE=1 tar -C "$package_dir" -czf "$update_archive" Mypeless.app
    go run scripts/sign-update-manifest.go "$update_manifest" "$update_archive" mygo.json
fi

# Distribute the same signed bundle without a disk-image mount.
ditto -c -k --sequesterRsrc --keepParent "$app" "$stage/$app_name.zip"
mv -f "$stage/$app_name.zip" "$zip"

app_bytes=$(find "$app" -type f -exec stat -f '%z' {} + | awk '{ total += $1 } END { printf "%.0f", total }')
printf '%s: %s bytes\n' "$app" "$app_bytes"
if [[ "$BUILD_DMG" == "1" ]]; then
    stat -f '%N: %z bytes' "$zip" "$dmg" "$executable"
else
    stat -f '%N: %z bytes' "$zip" "$executable"
fi
printf 'Primary macOS package: %s\n' "$zip"
