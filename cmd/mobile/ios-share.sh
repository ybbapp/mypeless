# Sourced by build-ios-keyboard.sh. Resolve before generating the MyGo config.
share_resolve() {
    share_profile=""
    share_group=""
    share_scheme=mypeless-remote
    local group=group.com.ybbapp.mypeless.ime
    if [[ "$channel" == beta ]]; then
        group+=.beta
        share_scheme+=-beta
    fi
    case "${INCLUDE_SHARE:-auto}" in
        0) echo 'Skipping MypelessShare (INCLUDE_SHARE=0)'; return 0 ;;
        auto|1) ;;
        *) echo 'Invalid INCLUDE_SHARE (expected auto, 0 or 1)' >&2; return 2 ;;
    esac
    share_profile=$(python3 - "$host_profile" "$host_id_preview.share" "$group" "${SHARE_PROFILE:-}" "${SHARE_DEVICE_UDID:-}" <<'PY'
import datetime, hashlib, pathlib, plistlib, subprocess, sys
host_path, bundle, group, explicit, udid = sys.argv[1:]

def decode(path):
    return plistlib.loads(subprocess.check_output(['security','cms','-D','-i',str(path)], stderr=subprocess.DEVNULL))

host = decode(host_path)
base = host['Entitlements']
groups = 'com.apple.security.application-groups'
team = 'com.apple.developer.team-identifier'
prefix = base['application-identifier'].split('.')[0]
identities = subprocess.run(['security','find-identity','-v','-p','codesigning'], capture_output=True, text=True).stdout.upper()
cert = next((c for c in host.get('DeveloperCertificates', []) if hashlib.sha1(c).hexdigest().upper() in identities), None)
paths = [pathlib.Path(explicit)] if explicit else []
if not explicit:
    for directory in ('Developer/Xcode/UserData', 'MobileDevice'):
        paths.extend((pathlib.Path.home()/'Library'/directory/'Provisioning Profiles').glob('*.mobileprovision'))
reason = 'missing exact profile for ' + bundle
matches = []
for path in paths:
    try:
        profile = decode(path)
        ent = profile['Entitlements']
    except Exception:
        if explicit: reason = 'cannot decode SHARE_PROFILE'
        continue
    if ent.get('application-identifier') != prefix + '.' + bundle:
        continue
    if not base.get(team) or ent.get(team) != base[team] or prefix not in profile.get('ApplicationIdentifierPrefix', []):
        reason = 'Team or AppIdentifierPrefix mismatch'
    elif profile.get('ExpirationDate', datetime.datetime.min) <= datetime.datetime.now(datetime.timezone.utc).replace(tzinfo=None):
        reason = 'expired share profile'
    elif group not in base.get(groups, []) or group not in ent.get(groups, []):
        reason = 'host and share must both authorize ' + group
    elif not cert or cert not in profile.get('DeveloperCertificates', []):
        reason = 'no common host signing certificate'
    elif (bool(base.get('get-task-allow')) != bool(ent.get('get-task-allow')) or
          bool(host.get('ProvisionsAllDevices')) != bool(profile.get('ProvisionsAllDevices')) or
          bool(host.get('ProvisionedDevices')) != bool(profile.get('ProvisionedDevices'))):
        reason = 'distribution type mismatch'
    elif host.get('ProvisionedDevices') and not (set([udid] if udid else host['ProvisionedDevices']) & set(profile['ProvisionedDevices'])):
        reason = 'device not covered by share profile'
    else:
        matches.append((profile['ExpirationDate'], str(path.resolve())))
if matches:
    print(max(matches)[1])
else:
    print('MypelessShare unavailable: ' + reason, file=sys.stderr)
PY
    ) || return 1
    if [[ -n "$share_profile" ]]; then
        share_group="$group"
    elif [[ "${INCLUDE_SHARE:-auto}" == 1 || -n "${SHARE_PROFILE:-}" ]]; then
        echo 'MypelessShare required. Check SHARE_PROFILE and App Group.' >&2
        return 1
    else
        echo 'Skipping MypelessShare (INCLUDE_SHARE=auto)'
    fi
}

# Can also build a standalone unsigned staging bundle without a profile.
share_prepare() {
    local dest="$work/MypelessShare.appex"
    mkdir -p "$dest"
    python3 - "$src/MypelessShare/Info.plist" "$dest/Info.plist" "$host_bundle_id" "$app_version" "$app_build_number" "$share_group" "$share_scheme" <<'PY'
import pathlib, plistlib, sys
source, target, host, version, build, group, scheme = sys.argv[1:]
info = plistlib.loads(pathlib.Path(source).read_bytes())
info.update(CFBundleIdentifier=host+'.share', CFBundleShortVersionString=version, CFBundleVersion=build,
            ShareAppGroup=group, ShareURLScheme=scheme)
if scheme.endswith('-beta'):
    info['CFBundleDisplayName'] += ' Beta'
pathlib.Path(target).write_bytes(plistlib.dumps(info))
PY
    xcrun --sdk iphoneos swiftc -sdk "$sdk" -target arm64-apple-ios16.0 -O -swift-version 5 \
        -application-extension -parse-as-library -module-name MypelessShare \
        -Xlinker -e -Xlinker _NSExtensionMain -Xlinker -rpath -Xlinker @executable_path/../../Frameworks \
        "$src/ShareInbox.swift" "$src/MypelessShare/ShareViewController.swift" -o "$dest/MypelessShare"
}

share_sign() {
    local bundle="$1/PlugIns/MypelessShare.appex"
    [[ -x "$bundle/MypelessShare" ]] || { echo 'Missing embedded MypelessShare' >&2; return 1; }
    cp "$share_profile" "$bundle/embedded.mobileprovision"
    security cms -D -i "$bundle/embedded.mobileprovision" > "$work/share-profile.plist"
    python3 - "$work/share-profile.plist" "$work/share-entitlements.plist" "$identity" "$share_group" "$host_bundle_id.share" <<'PY'
import hashlib, pathlib, plistlib, sys
source, target, identity, group, bundle = sys.argv[1:]
profile = plistlib.loads(pathlib.Path(source).read_bytes())
ent = profile['Entitlements']
if identity.lower() not in [hashlib.sha1(c).hexdigest() for c in profile['DeveloperCertificates']]:
    sys.exit('Share profile does not cover host signing identity')
if ent['application-identifier'].partition('.')[2] != bundle or group not in ent['com.apple.security.application-groups']:
    sys.exit('Share profile ID or App Group mismatch')
minimal = {k: ent[k] for k in ('application-identifier','com.apple.developer.team-identifier','get-task-allow') if k in ent}
minimal['com.apple.security.application-groups'] = [group]
pathlib.Path(target).write_bytes(plistlib.dumps(minimal))
PY
    codesign --remove-signature "$bundle"
    codesign --force --sign "$identity" --entitlements "$work/share-entitlements.plist" --generate-entitlement-der "$bundle"
}

share_verify() {
    local bundle="$1/PlugIns/MypelessShare.appex"
    if [[ -z "$share_profile" ]]; then
        [[ ! -e "$bundle" ]] || { echo 'Unexpected embedded MypelessShare' >&2; return 1; }
        return 0
    fi
    codesign --verify --strict "$bundle"
    cmp "$share_profile" "$bundle/embedded.mobileprovision"
    codesign -d --entitlements - --xml "$bundle" > "$work/share-signed.plist"
    python3 - "$work/share-entitlements.plist" "$work/share-signed.plist" "$1/Info.plist" "$bundle/Info.plist" "$share_scheme" <<'PY'
import pathlib, plistlib, sys
expected, signed, host, share = [plistlib.loads(pathlib.Path(p).read_bytes()) for p in sys.argv[1:5]]
if signed != expected:
    sys.exit('Share signed entitlements differ from minimal profile subset')
if share['CFBundleIdentifier'] != host['CFBundleIdentifier']+'.share' or share['ShareURLScheme'] != sys.argv[5]:
    sys.exit('Share ID or URL scheme mismatch')
for key in ('CFBundleVersion','CFBundleShortVersionString','ShareAppGroup'):
    if host[key] != share[key]: sys.exit('Host/share mismatch: '+key)
PY
}
