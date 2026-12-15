#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
unset CGO_ENABLED
sdk=$(xcrun --sdk iphoneos --show-sdk-path)
work=$(mktemp -d "$PWD/cmd/mobile/.keyboard.XXXXXX")
trap 'rm -rf "$work"' EXIT
src=internal/mobileapp/ios
appex="$work/MypelessKeyboard.appex"
mkdir -p "$appex"
ln -s "$PWD/cmd/mobile/main.go" "$work/entry.go"
python3 - "$work" <<'PY'
import json, pathlib, plistlib, sys
work = pathlib.Path(sys.argv[1])
root = work.parent
config = json.loads((root / 'mygo.json').read_text())
config['version'] = json.loads(pathlib.Path('mygo.json').read_text())['version']
config['out'] = 'out'
config['icon'] = str((root / config['icon']).resolve())
config['ios']['extensions'] = [{'path': 'MypelessKeyboard.appex'}]
(work / 'mygo.json').write_text(json.dumps(config, ensure_ascii=False))
info = plistlib.loads(pathlib.Path('internal/mobileapp/ios/MypelessKeyboard/Info.plist').read_bytes())
info.update(CFBundleShortVersionString=config['version'], CFBundleVersion=config['ios']['buildNumber'],
            CFBundleIdentifier=config['identifier'] + '.keyboard')
(work / 'MypelessKeyboard.appex/Info.plist').write_bytes(plistlib.dumps(info))
PY
xcrun --sdk iphoneos swiftc -sdk "$sdk" -target arm64-apple-ios16.0 -O -swift-version 5 \
    -application-extension -parse-as-library -module-name MypelessKeyboard \
    -Xlinker -e -Xlinker _NSExtensionMain -Xlinker -rpath -Xlinker @executable_path/../../Frameworks \
    "$src/IMECompute.swift" "$src/MypelessKeyboard/KeyboardViewController.swift" -o "$appex/MypelessKeyboard"
export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-checklinkname=0"
go tool mygo build -platform ios "$work"
ipa=("$work"/out/ios-arm64/*.ipa)
ditto -x -k "${ipa[0]}" "$work/unpacked"
app=("$work"/unpacked/Payload/*.app)
codesign -d --extract-certificates="$work/cert" "${app[0]}"
identity=$(shasum -a 1 "$work/cert0" | awk '{print $1}')
for bundle in "${app[0]}/PlugIns/MypelessKeyboard.appex" "${app[0]}"; do
    codesign -d --entitlements - --xml "$bundle" > "$work/entitlements.plist"
    python3 - "$work/entitlements.plist" <<'PY'
import pathlib, plistlib, sys
path = pathlib.Path(sys.argv[1])
ent = plistlib.loads(path.read_bytes())
app = ent['application-identifier']
prefix = app.split('.')[0]
shared = prefix + '.com.ybbapp.mypeless.ime.config'
allowed = ent.get('keychain-access-groups', [])
if prefix + '.*' not in allowed and shared not in allowed:
    sys.exit('Provisioning profile does not allow the shared IME Keychain group')
groups = []
for g in ([prefix + '.*'] if prefix + '.*' in allowed else []) + list(allowed) + [app, shared]:
    if g not in groups:
        groups.append(g)
ent['keychain-access-groups'] = groups
path.write_bytes(plistlib.dumps(ent))
PY
    codesign --force --sign "$identity" --entitlements "$work/entitlements.plist" --generate-entitlement-der "$bundle"
done
codesign --verify --strict --deep "${app[0]}"
mkdir -p build/ios-arm64
output="build/ios-arm64/${ipa[0]##*/}"
ditto -c -k --norsrc "$work/unpacked" "${output%.ipa}-keyboard.ipa"
echo "${output%.ipa}-keyboard.ipa"
