#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
unset CGO_ENABLED
channel="${CHANNEL:-stable}"
case "$channel" in
    stable|beta) ;;
    *) echo "Error: invalid CHANNEL=$channel (expected stable or beta)" >&2; exit 2 ;;
esac
include_watch="${INCLUDE_WATCH:-1}"
case "$include_watch" in
    0|1) ;;
    *) echo "Error: invalid INCLUDE_WATCH=$include_watch (expected 0 or 1)" >&2; exit 2 ;;
esac
if [[ $# == 0 ]]; then
    exec bash scripts/install-ios.sh --build-only
fi
watch_profile="${WATCH_PROFILE:-}"
if [[ $# == 3 ]]; then
    host_profile=$1
    keyboard_profile=$2
    output=$3
elif [[ $# == 4 ]]; then
    host_profile=$1
    keyboard_profile=$2
    watch_profile=$3
    output=$4
else
    echo "Expected <host_profile> <keyboard_profile> [watch_profile] <output.ipa>. Run scripts/install-ios.sh --build-only." >&2
    exit 1
fi
if [[ ! -f "$host_profile" || ! -f "$keyboard_profile" ]]; then
    echo "Expected valid host and .keyboard provisioning profiles. Run scripts/install-ios.sh --build-only." >&2
    exit 1
fi
if [[ "$include_watch" == "1" ]]; then
    if [[ -z "$watch_profile" || ! -f "$watch_profile" ]]; then
        echo "Missing valid watch provisioning profile. Pass it as the 3rd arg, set WATCH_PROFILE, or set INCLUDE_WATCH=0." >&2
        exit 1
    fi
fi
sdk=$(xcrun --sdk iphoneos --show-sdk-path)
work=$(mktemp -d "$PWD/cmd/mobile/.keyboard.XXXXXX")
trap 'rm -rf "$work"' EXIT
src=internal/mobileapp/ios
appex="$work/MypelessKeyboard.appex"
mkdir -p "$appex"
ln -s "$PWD/cmd/mobile/main.go" "$work/entry.go"
meta=$(python3 - "$work" "$host_profile" "$keyboard_profile" "$channel" <<'PY'
import json, pathlib, plistlib, sys
work = pathlib.Path(sys.argv[1])
channel = sys.argv[4]
root = work.parent
config = json.loads((root / 'mygo.json').read_text())
config['version'] = json.loads(pathlib.Path('mygo.json').read_text())['version']
config['out'] = 'out'
config['icon'] = str((root / config['icon']).resolve())
if channel == 'beta':
    config['name'] = 'Mypeless Remote Beta'
    config['slug'] = 'mypeless-remote-beta'
    config['identifier'] = 'com.ybbapp.mypeless.remote.beta'
    config['urlSchemes'] = ['mypeless-remote-beta']
config['ios']['provisioningProfile'] = sys.argv[2]
config['ios']['extensions'] = [{'path': 'MypelessKeyboard.appex', 'provisioningProfile': sys.argv[3]}]
(work / 'mygo.json').write_text(json.dumps(config, ensure_ascii=False))
info = plistlib.loads(pathlib.Path('internal/mobileapp/ios/MypelessKeyboard/Info.plist').read_bytes())
if channel == 'beta':
    info['CFBundleDisplayName'] = 'Mypeless 语音 Beta'
info.update(CFBundleShortVersionString=config['version'], CFBundleVersion=config['ios']['buildNumber'],
            CFBundleIdentifier=config['identifier'] + '.keyboard')
(work / 'MypelessKeyboard.appex/Info.plist').write_bytes(plistlib.dumps(info))
print(f"{config['identifier']}\t{config['version']}\t{config['ios']['buildNumber']}")
PY
)
IFS=$'\t' read -r host_bundle_id app_version app_build_number <<< "$meta"
watch_bundle_id="${host_bundle_id}.watchkitapp"
xcrun --sdk iphoneos swiftc -sdk "$sdk" -target arm64-apple-ios16.0 -O -swift-version 5 \
    -application-extension -parse-as-library -module-name MypelessKeyboard \
    -Xlinker -e -Xlinker _NSExtensionMain -Xlinker -rpath -Xlinker @executable_path/../../Frameworks \
    "$src/IMECompute.swift" "$src/MypelessKeyboard/"*.swift -o "$appex/MypelessKeyboard"
if [[ "$include_watch" == "1" ]]; then
    echo "Building MypelessWatch.app ($watch_bundle_id, companion=$host_bundle_id, version=$app_version/$app_build_number)..."
    watch_derived="$work/watch-derived"
    xcodebuild \
        -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
        -scheme MypelessWatch \
        -destination 'generic/platform=watchOS' \
        -configuration Release \
        -derivedDataPath "$watch_derived" \
        CODE_SIGNING_ALLOWED=NO \
        PRODUCT_BUNDLE_IDENTIFIER="$watch_bundle_id" \
        MYPELESS_COMPANION_BUNDLE_ID="$host_bundle_id" \
        MARKETING_VERSION="$app_version" \
        CURRENT_PROJECT_VERSION="$app_build_number" \
        build
    watch_built="$watch_derived/Build/Products/Release-watchos/MypelessWatch.app"
    [[ -d "$watch_built" ]] || { echo "Missing built MypelessWatch.app at $watch_built" >&2; exit 1; }
fi
if [[ "$channel" == "beta" ]]; then
    export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-X github.com/ybbapp/mypeless/internal/mobileapp.defaultBaseURL=https://mypeless-beta.ybbapp.com"
fi
export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-checklinkname=0"
go tool mygo build -platform ios "$work"
ipa=("$work"/out/ios-arm64/*.ipa)
ditto -x -k "${ipa[0]}" "$work/unpacked"
app=("$work"/unpacked/Payload/*.app)
[[ -x "${app[0]}/PlugIns/MypelessKeyboard.appex/MypelessKeyboard" ]] || { echo "Missing embedded keyboard" >&2; exit 1; }
codesign -d --extract-certificates="$work/cert" "${app[0]}"
identity=$(shasum -a 1 "$work/cert0" | awk '{print $1}')
# Re-sign strictly inside-out: Watch -> Keyboard .appex -> Host iOS .app.
if [[ "$include_watch" == "1" ]]; then
    watch_app="${app[0]}/Watch/MypelessWatch.app"
    mkdir -p "${app[0]}/Watch"
    rm -rf "$watch_app"
    ditto "$watch_built" "$watch_app"
    cp "$watch_profile" "$watch_app/embedded.mobileprovision"
    security cms -D -i "$watch_profile" > "$work/watch-profile.plist"
    python3 - "$work/watch-profile.plist" "$work/watch-entitlements.plist" "$watch_bundle_id" "$identity" <<'PY'
import hashlib, pathlib, plistlib, sys
profile_path, ent_path, want_id, want_sha1 = sys.argv[1:5]
profile = plistlib.loads(pathlib.Path(profile_path).read_bytes())
ent = dict(profile.get('Entitlements', {}))
app_id = ent.get('application-identifier', '')
if '.' not in app_id or app_id.split('.', 1)[1] != want_id:
    sys.exit(f'Watch provisioning profile application-identifier ({app_id}) does not match {want_id}')
certs = profile.get('DeveloperCertificates', [])
cert_sha1s = {hashlib.sha1(c).hexdigest().lower() for c in certs}
if want_sha1.lower() not in cert_sha1s:
    sys.exit(f'Watch provisioning profile does not include host signing certificate {want_sha1}')
# Wildcards belong only in the profile. Keep the Watch app's private default group.
allowed = ent.get('keychain-access-groups', [])
if allowed:
    if not any(g == app_id or (g.endswith('*') and app_id.startswith(g[:-1])) for g in allowed):
        sys.exit('Watch provisioning profile does not authorize its own Keychain group')
    ent['keychain-access-groups'] = [app_id]
pathlib.Path(ent_path).write_bytes(plistlib.dumps(ent))
PY
    if [[ -d "$watch_app/Frameworks" ]]; then
        while IFS= read -r -d '' nested; do
            codesign --force --sign "$identity" "$nested"
        done < <(find "$watch_app/Frameworks" -maxdepth 1 \( -name '*.framework' -o -name '*.dylib' \) -print0)
    fi
    if [[ -d "$watch_app/PlugIns" ]]; then
        while IFS= read -r -d '' nested; do
            codesign --force --sign "$identity" "$nested"
        done < <(find "$watch_app/PlugIns" -maxdepth 1 -name '*.appex' -print0)
    fi
    codesign --force --sign "$identity" --entitlements "$work/watch-entitlements.plist" --generate-entitlement-der "$watch_app"
    codesign --verify --strict --deep "$watch_app"
fi
for bundle in "${app[0]}/PlugIns/MypelessKeyboard.appex" "${app[0]}"; do
    codesign -d --entitlements - --xml "$bundle" > "$work/entitlements.plist"
    security cms -D -i "$bundle/embedded.mobileprovision" > "$work/profile.plist"
    python3 - "$work/entitlements.plist" "$work/profile.plist" "$channel" <<'PY'
import pathlib, plistlib, sys
path = pathlib.Path(sys.argv[1])
channel = sys.argv[3]
ent = plistlib.loads(path.read_bytes())
app = ent['application-identifier']
prefix = app.split('.')[0]
is_beta = channel == 'beta' or '.beta' in app.split('.')
shared = prefix + ('.com.ybbapp.mypeless.ime.config.beta' if is_beta else '.com.ybbapp.mypeless.ime.config')
profile = plistlib.loads(pathlib.Path(sys.argv[2]).read_bytes())['Entitlements']
allowed = profile.get('keychain-access-groups', [])
for group in (app, shared):
    if '*' in group or not any(g == group or (g.endswith('*') and group.startswith(g[:-1])) for g in allowed):
        sys.exit('Provisioning profile does not authorize the required IME Keychain group')
# Wildcards belong only in the profile. Keep the private default group first.
ent['keychain-access-groups'] = [app, shared]
path.write_bytes(plistlib.dumps(ent))
PY
    codesign --remove-signature "$bundle"
    codesign --sign "$identity" --entitlements "$work/entitlements.plist" --generate-entitlement-der "$bundle"
done
codesign --verify --strict --deep "${app[0]}"
mkdir -p "$(dirname "$output")"
ditto -c -k --norsrc "$work/unpacked" "$output"
echo "$output"
