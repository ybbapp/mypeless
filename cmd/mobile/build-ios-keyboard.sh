#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
unset CGO_ENABLED
channel="${CHANNEL:-stable}"
case "$channel" in
    stable|beta) ;;
    *) echo "Error: invalid CHANNEL=$channel (expected stable or beta)" >&2; exit 2 ;;
esac
if [[ $# == 0 ]]; then
    exec bash scripts/install-ios.sh --build-only
fi
if [[ $# != 3 || ! -f "$1" || ! -f "$2" ]]; then
    echo "Expected host and .keyboard profiles and an IPA output path. Run scripts/install-ios.sh --build-only." >&2
    exit 1
fi
output=$3
sdk=$(xcrun --sdk iphoneos --show-sdk-path)
work=$(mktemp -d "$PWD/cmd/mobile/.keyboard.XXXXXX")
trap 'rm -rf "$work"' EXIT
src=internal/mobileapp/ios
appex="$work/MypelessKeyboard.appex"
mkdir -p "$appex"
ln -s "$PWD/cmd/mobile/main.go" "$work/entry.go"
python3 - "$work" "$1" "$2" "$channel" <<'PY'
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
PY
xcrun --sdk iphoneos swiftc -sdk "$sdk" -target arm64-apple-ios16.0 -O -swift-version 5 \
    -application-extension -parse-as-library -module-name MypelessKeyboard \
    -Xlinker -e -Xlinker _NSExtensionMain -Xlinker -rpath -Xlinker @executable_path/../../Frameworks \
    "$src/IMECompute.swift" "$src/MypelessKeyboard/"*.swift -o "$appex/MypelessKeyboard"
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
