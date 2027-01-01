#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
unset CGO_ENABLED
channel="${CHANNEL:-stable}"
case "$channel" in
    stable|beta) ;;
    *) echo "Error: invalid CHANNEL=$channel (expected stable or beta)" >&2; exit 2 ;;
esac
storage="${IME_STORAGE:-auto}"
case "$storage" in
    auto|group|keychain) ;;
    *) echo "Invalid IME_STORAGE=$storage (expected auto, group or keychain)" >&2; exit 2 ;;
esac
include_watch="${INCLUDE_WATCH:-1}"
case "$include_watch" in
    0|1) ;;
    *) echo "Error: invalid INCLUDE_WATCH=$include_watch (expected 0 or 1)" >&2; exit 2 ;;
esac
include_live_activity="${INCLUDE_LIVE_ACTIVITY:-1}"
case "$include_live_activity" in
    0|1) ;;
    *) echo "Error: invalid INCLUDE_LIVE_ACTIVITY=$include_live_activity (expected 0 or 1)" >&2; exit 2 ;;
esac
allow_prov_updates="${ALLOW_PROVISIONING_UPDATES:-0}"
case "$allow_prov_updates" in
    0|1) ;;
    *) echo "Error: invalid ALLOW_PROVISIONING_UPDATES=$allow_prov_updates (expected 0 or 1)" >&2; exit 2 ;;
esac
# shellcheck source=scripts/ios-bundle-id.sh
source scripts/ios-bundle-id.sh
require_unlocked_console() {
    if ! python3 - <<'PY'
import plistlib, subprocess, sys
try:
    raw = subprocess.check_output(["ioreg", "-n", "Root", "-d1", "-a"], stderr=subprocess.DEVNULL)
    data = plistlib.loads(raw)
except Exception:
    sys.exit(0)
if data.get("IOConsoleLocked", False):
    sys.exit(1)
for user in data.get("IOConsoleUsers", []):
    if user.get("CGSSessionScreenIsLocked", False):
        sys.exit(1)
sys.exit(0)
PY
    then
        echo "Error: Mac console is locked. Refusing to run xcodebuild -allowProvisioningUpdates while locked." >&2
        exit 1
    fi
}
find_live_activity_profile() {
    local want_id="$1"
    local host_profile_path="$2"
    python3 - "$want_id" "$host_profile_path" <<'PY'
import datetime, glob, hashlib, os, plistlib, subprocess, sys
want_id, host_profile_path = sys.argv[1], sys.argv[2]
now = datetime.datetime.now(datetime.timezone.utc)
host_xml = subprocess.check_output(["security", "cms", "-D", "-i", host_profile_path], stderr=subprocess.DEVNULL)
host_prof = plistlib.loads(host_xml)
host_certs = {hashlib.sha1(c).hexdigest().lower() for c in host_prof.get("DeveloperCertificates", [])}
host_devs = set(host_prof.get("ProvisionedDevices", []))
dirs = [
    os.path.expanduser("~/Library/Developer/Xcode/UserData/Provisioning Profiles"),
    os.path.expanduser("~/Library/MobileDevice/Provisioning Profiles"),
]
candidates = []
for d in dirs:
    for path in glob.glob(os.path.join(d, "*.mobileprovision")):
        try:
            xml = subprocess.check_output(["security", "cms", "-D", "-i", path], stderr=subprocess.DEVNULL)
            data = plistlib.loads(xml)
        except Exception:
            continue
        exp = data.get("ExpirationDate")
        if not exp:
            continue
        if exp.tzinfo is None:
            exp = exp.replace(tzinfo=datetime.timezone.utc)
        if exp <= now:
            continue
        ent = data.get("Entitlements", {})
        app_id = ent.get("application-identifier", "")
        if "." not in app_id:
            continue
        _, suffix = app_id.split(".", 1)
        if suffix != want_id:
            continue
        if not ent.get("get-task-allow", False):
            continue
        certs = {hashlib.sha1(c).hexdigest().lower() for c in data.get("DeveloperCertificates", [])}
        if host_certs and not (host_certs & certs):
            continue
        devs = set(data.get("ProvisionedDevices", []))
        if host_devs and not host_devs.issubset(devs):
            continue
        created = data.get("CreationDate") or datetime.datetime.min.replace(tzinfo=datetime.timezone.utc)
        if created.tzinfo is None:
            created = created.replace(tzinfo=datetime.timezone.utc)
        candidates.append((exp, created, path))
if not candidates:
    sys.exit(1)
candidates.sort(key=lambda item: (item[0], item[1]), reverse=True)
print(candidates[0][2])
PY
}
resolve_team_id() {
    ios_bundle_resolve_team_id
}
refresh_live_activity_profile() {
    local want_id="$1"
    require_unlocked_console
    local team_id
    if ! team_id=$(resolve_team_id); then
        echo "Error: cannot resolve Apple Team ID from APPLE_TEAM_ID or Xcode accounts." >&2
        return 1
    fi
    echo "Refreshing iOS development provisioning profile for $want_id (team $team_id)..."
    local tmpdir
    tmpdir=$(mktemp -d)
    trap 'rm -rf "$tmpdir"' RETURN
    mkdir -p "$tmpdir/App.xcodeproj/xcshareddata/xcschemes" "$tmpdir/Sources"
    cat > "$tmpdir/App.xcodeproj/xcshareddata/xcschemes/ProvisionBootstrap.xcscheme" <<'SCHEME'
<?xml version="1.0" encoding="UTF-8"?>
<Scheme LastUpgradeVersion = "1600" version = "1.7">
   <BuildAction parallelizeBuildables = "YES" buildImplicitDependencies = "YES">
      <BuildActionEntries>
         <BuildActionEntry buildForTesting = "NO" buildForRunning = "YES" buildForProfiling = "NO" buildForArchiving = "NO" buildForAnalyzing = "NO">
            <BuildableReference BuildableIdentifier = "primary" BlueprintIdentifier = "1010" BuildableName = "ProvisionBootstrap.app" BlueprintName = "ProvisionBootstrap" ReferencedContainer = "container:App.xcodeproj"/>
         </BuildActionEntry>
      </BuildActionEntries>
   </BuildAction>
</Scheme>
SCHEME
    cat > "$tmpdir/Sources/App.swift" <<'SWIFT'
import UIKit
@main
class AppDelegate: UIResponder, UIApplicationDelegate {}
SWIFT
    cat > "$tmpdir/Sources/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>${want_id}</string>
<key>CFBundleName</key><string>ProvisionBootstrap</string>
<key>CFBundleExecutable</key><string>ProvisionBootstrap</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>1.0</string>
<key>CFBundleVersion</key><string>1</string>
</dict></plist>
PLIST
    cat > "$tmpdir/App.xcodeproj/project.pbxproj" <<'PBX'
// !$*UTF8*$!
{
	archiveVersion = 1;
	classes = {};
	objectVersion = 56;
	objects = {
		1001 = { isa = PBXFileReference; lastKnownFileType = sourcecode.swift; path = Sources/App.swift; sourceTree = "<group>"; };
		1002 = { isa = PBXFileReference; explicitFileType = wrapper.application; includeInIndex = 0; path = ProvisionBootstrap.app; sourceTree = BUILT_PRODUCTS_DIR; };
		1003 = { isa = PBXBuildFile; fileRef = 1001; };
		1004 = { isa = PBXSourcesBuildPhase; buildActionMask = 2147483647; files = (1003,); runOnlyForDeploymentPostprocessing = 0; };
		1005 = { isa = PBXGroup; children = (1001, 1002,); sourceTree = "<group>"; };
		1006 = {
			isa = XCBuildConfiguration;
			buildSettings = {
				CODE_SIGN_STYLE = Automatic;
				DEVELOPMENT_TEAM = __TEAM_ID__;
				INFOPLIST_FILE = Sources/Info.plist;
				IPHONEOS_DEPLOYMENT_TARGET = 16.2;
				PRODUCT_BUNDLE_IDENTIFIER = "__BUNDLE_ID__";
				PRODUCT_NAME = ProvisionBootstrap;
				SDKROOT = iphoneos;
				SWIFT_VERSION = 5.0;
				TARGETED_DEVICE_FAMILY = "1,2";
			};
			name = Debug;
		};
		1007 = { isa = XCConfigurationList; buildConfigurations = (1006,); defaultConfigurationIsVisible = 0; defaultConfigurationName = Debug; };
		1008 = { isa = XCBuildConfiguration; buildSettings = { SDKROOT = iphoneos; }; name = Debug; };
		1009 = { isa = XCConfigurationList; buildConfigurations = (1008,); defaultConfigurationIsVisible = 0; defaultConfigurationName = Debug; };
		1010 = {
			isa = PBXNativeTarget;
			buildConfigurationList = 1007;
			buildPhases = (1004,);
			buildRules = ();
			dependencies = ();
			name = ProvisionBootstrap;
			productName = ProvisionBootstrap;
			productReference = 1002;
			productType = "com.apple.product-type.application";
		};
		1011 = {
			isa = PBXProject;
			attributes = {
				LastUpgradeCheck = 1600;
				TargetAttributes = { 1010 = { DevelopmentTeam = __TEAM_ID__; ProvisioningStyle = Automatic; }; };
			};
			buildConfigurationList = 1009;
			compatibilityVersion = "Xcode 14.0";
			mainGroup = 1005;
			productRefGroup = 1005;
			projectDirPath = "";
			projectRoot = "";
			targets = (1010,);
		};
	};
	rootObject = 1011;
}
PBX
    sed -i '' -e "s|__TEAM_ID__|${team_id}|g" -e "s|__BUNDLE_ID__|${want_id}|g" "$tmpdir/App.xcodeproj/project.pbxproj"
    xcodebuild \
        -project "$tmpdir/App.xcodeproj" \
        -scheme ProvisionBootstrap \
        -configuration Debug \
        -destination "generic/platform=iOS" \
        -allowProvisioningUpdates \
        -allowProvisioningDeviceRegistration \
        CODE_SIGN_STYLE=Automatic \
        DEVELOPMENT_TEAM="$team_id" \
        PRODUCT_BUNDLE_IDENTIFIER="$want_id" \
        build
}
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
live_activity_profile="${LIVE_ACTIVITY_PROFILE:-}"
ios_bundle_resolve "$channel"
host_id_preview="$IOS_RESOLVED_BUNDLE_ID"
source cmd/mobile/ios-share.sh
share_resolve
echo "Using iOS host Bundle ID: $host_id_preview ($IOS_RESOLVED_BUNDLE_ID_REASON)"
live_activity_bundle_id="${host_id_preview}.liveactivity"
if [[ "$include_live_activity" == "1" ]]; then
    if [[ -n "$live_activity_profile" ]]; then
        [[ -f "$live_activity_profile" ]] || { echo "Invalid LIVE_ACTIVITY_PROFILE=$live_activity_profile" >&2; exit 1; }
    elif live_activity_profile=$(find_live_activity_profile "$live_activity_bundle_id" "$host_profile"); then
        echo "Using Live Activity profile: $live_activity_profile"
    elif [[ "$allow_prov_updates" == "1" ]]; then
        refresh_live_activity_profile "$live_activity_bundle_id"
        if ! live_activity_profile=$(find_live_activity_profile "$live_activity_bundle_id" "$host_profile"); then
            echo "Error: provisioning profile for $live_activity_bundle_id was not created/refreshed." >&2
            exit 1
        fi
        echo "Created Live Activity profile: $live_activity_profile"
    else
        echo "Missing valid development profile for $live_activity_bundle_id. Unlock Mac and re-run with ALLOW_PROVISIONING_UPDATES=1, pass LIVE_ACTIVITY_PROFILE=<path>, or set INCLUDE_LIVE_ACTIVITY=0." >&2
        exit 1
    fi
fi
# shellcheck source=scripts/build-env.sh
source scripts/build-env.sh
meta=$(python3 - "$work" "$host_profile" "$keyboard_profile" "$channel" "$include_live_activity" "$live_activity_profile" "$host_id_preview" "$share_profile" <<'PY'
import json, os, pathlib, plistlib, sys
work = pathlib.Path(sys.argv[1])
channel = sys.argv[4]
include_live = sys.argv[5] == '1'
live_profile = sys.argv[6]
host_bundle_id = sys.argv[7]
root = work.parent
config = json.loads((root / 'mygo.json').read_text())
config['version'] = json.loads(pathlib.Path('mygo.json').read_text())['version']
config['out'] = 'out'
config['icon'] = str((root / config['icon']).resolve())
config['identifier'] = host_bundle_id
if channel == 'beta':
    config['name'] = 'Mypeless Remote Beta'
    config['slug'] = 'mypeless-remote-beta'
    config['urlSchemes'] = ['mypeless-remote-beta']
info_plist = dict(config['ios'].get('infoPlist') or {})
info_plist['NSSupportsLiveActivities'] = True
info_plist['NSSupportsLiveActivitiesFrequentUpdates'] = False
config['ios']['infoPlist'] = info_plist
config['ios']['provisioningProfile'] = sys.argv[2]
extensions = [{'path': 'MypelessKeyboard.appex', 'provisioningProfile': sys.argv[3]}]
if include_live:
    extensions.append({'path': 'MypelessLiveActivity.appex', 'provisioningProfile': live_profile})
if sys.argv[8]:
    extensions.append({'path': 'MypelessShare.appex', 'provisioningProfile': sys.argv[8]})
config['ios']['extensions'] = extensions
(work / 'mygo.json').write_text(json.dumps(config, ensure_ascii=False))
info = plistlib.loads(pathlib.Path('internal/mobileapp/ios/MypelessKeyboard/Info.plist').read_bytes())
if channel == 'beta':
    info['CFBundleDisplayName'] = 'Mypeless 语音 Beta'
info.update(CFBundleShortVersionString=config['version'], CFBundleVersion=config['ios']['buildNumber'],
            CFBundleIdentifier=config['identifier'] + '.keyboard',
            MypelessBuildMode=os.environ.get('MYPELESS_BUILD_MODE', 'debug'),
            MypelessBuildTime=os.environ.get('MYPELESS_BUILD_TIME', ''),
            MypelessGitCommit=os.environ.get('MYPELESS_GIT_COMMIT', ''))
(work / 'MypelessKeyboard.appex/Info.plist').write_bytes(plistlib.dumps(info))
if include_live:
    live_dir = work / 'MypelessLiveActivity.appex'
    live_dir.mkdir(parents=True, exist_ok=True)
    live_info = plistlib.loads(pathlib.Path('internal/mobileapp/ios/MypelessLiveActivity/Info.plist').read_bytes())
    if channel == 'beta':
        live_info['CFBundleDisplayName'] = 'Mypeless Beta'
    live_info.update(CFBundleShortVersionString=config['version'], CFBundleVersion=config['ios']['buildNumber'],
                     CFBundleIdentifier=config['identifier'] + '.liveactivity',
                     MinimumOSVersion='16.2')
    (live_dir / 'Info.plist').write_bytes(plistlib.dumps(live_info))
print(f"{config['identifier']}\t{config['version']}\t{config['ios']['buildNumber']}")
PY
)
IFS=$'\t' read -r host_bundle_id app_version app_build_number <<< "$meta"
watch_bundle_id="${host_bundle_id}.watchkitapp"
if [[ -n "$share_profile" ]]; then share_prepare; fi
xcrun --sdk iphoneos swiftc -sdk "$sdk" -target arm64-apple-ios16.0 -O -swift-version 5 \
    -application-extension -parse-as-library -module-name MypelessKeyboard \
    -Xlinker -e -Xlinker _NSExtensionMain -Xlinker -rpath -Xlinker @executable_path/../../Frameworks \
    "$src/IMECompute.swift" "$src/MPYFile.swift" "$src/AssocPack.swift" "$src/LanguageModelPack.swift" "$src/IMEPackStore.swift" "$src/UserLexiconStore.swift" "$src/SyncedClipboardStore.swift" \
    "$src/MypelessKeyboard/"*.swift -o "$appex/MypelessKeyboard"
if [[ "$include_live_activity" == "1" ]]; then
    echo "Building MypelessLiveActivity.appex ($live_activity_bundle_id)..."
    live_appex="$work/MypelessLiveActivity.appex"
    xcrun --sdk iphoneos swiftc -sdk "$sdk" -target arm64-apple-ios16.2 -O -swift-version 5 \
        -application-extension -parse-as-library -module-name MypelessLiveActivity \
        -Xlinker -rpath -Xlinker @executable_path/../../Frameworks \
        "$src/MypelessLiveActivity/"*.swift -o "$live_appex/MypelessLiveActivity"
fi

ime_pack_tier="${IME_PACK_TIER:-seed}"
case "$ime_pack_tier" in
    seed|full) ;;
    *) echo "Error: invalid IME_PACK_TIER=$ime_pack_tier (expected seed or full)" >&2; exit 2 ;;
esac
if [[ -z "${IME_DIST:-}" ]]; then
    if [[ "$ime_pack_tier" == "full" ]]; then
        dist="$HOME/Library/Caches/mypeless/ime/v2"
        if [[ ! -f "$dist/base-zh.pack" && -f "$HOME/.cache/mypeless/ime/v2/base-zh.pack" ]]; then
            dist="$HOME/.cache/mypeless/ime/v2"
        fi
    else
        dist="$HOME/Library/Caches/mypeless/ime/v2/seed"
        if [[ ! -f "$dist/base-zh.pack" && -f "$HOME/.cache/mypeless/ime/v2/seed/base-zh.pack" ]]; then
            dist="$HOME/.cache/mypeless/ime/v2/seed"
        fi
    fi
else
    dist="$IME_DIST"
fi
echo "Using IME pack dir: $dist (tier=$ime_pack_tier)"
if [[ "${REQUIRE_IME_PACK:-0}" == 1 ]]; then
    required_packs=(base-zh.pack base-en.pack)
    if [[ "${IME_NO_ASSOC:-0}" != 1 && "${IME_NO_ASSOC:-}" != true ]]; then
        required_packs+=(assoc-zh.pack)
    fi
    [[ -f "$dist/manifest.json" ]] || {
        echo "Missing IME manifest in $dist. Run make ime-check-seed (or make ime-check for full) first." >&2; exit 1;
    }
    [[ -f "$dist/ime-base-manifest.json" ]] || {
        echo "Missing ime-base-manifest.json in $dist. Run make ime-build-all first." >&2; exit 1;
    }
    for pack_name in "${required_packs[@]}"; do
        [[ -f "$dist/$pack_name" ]] || {
            echo "Missing required IME pack $dist/$pack_name. Run make ime-check-seed (or make ime-check for full) first." >&2; exit 1;
        }
    done
    if [[ "$ime_pack_tier" == "seed" ]] && grep -q '^ime-check-seed:' Makefile; then
        make ime-check-seed IME_SEED_DIST="$work/ime-check"
        for pack_name in "${required_packs[@]}" ime-base-manifest.json; do
            cmp "$work/ime-check/$pack_name" "$dist/$pack_name"
        done
    elif [[ "$ime_pack_tier" == "full" ]] && grep -q '^ime-check:' Makefile; then
        make ime-check IME_DIST="$work/ime-check"
        for pack_name in "${required_packs[@]}" ime-base-manifest.json; do
            cmp "$work/ime-check/$pack_name" "$dist/$pack_name"
        done
    fi
fi
if [[ -f "$dist/base-zh.pack" || -f "$dist/base-en.pack" || -f "$dist/assoc-zh.pack" ]]; then
    # The signed extension checks only the header and individual accesses.
    # Fully validate even externally supplied packs before embedding them.
    cat > "$work/main.swift" <<'SWIFT'
import Foundation
let kind = CommandLine.arguments[1]
let path = URL(fileURLWithPath: CommandLine.arguments[2])
let maxBytes = Int(CommandLine.arguments[3]) ?? MPYFile.maxBaseSize
do {
    switch kind {
    case "mpy":
        let pack = try MPYFile(url: path, personal: false)
        guard pack.byteSize <= maxBytes else { throw MPYError.tooLarge }
    case "mpa":
        let assoc = try AssocPack(url: path, bundled: false)
        guard assoc.byteSize <= maxBytes else { throw MPYError.tooLarge }
    default:
        throw MPYError.invalid
    }
} catch {
    fputs("Invalid \(kind) pack: \(path.lastPathComponent)\n", stderr)
    exit(1)
}
SWIFT
    xcrun --sdk macosx swiftc -O "$src/MPYFile.swift" "$src/AssocPack.swift" "$work/main.swift" -o "$work/check-pack"
fi
if [[ -f "$dist/base-zh.pack" ]]; then
    cp "$dist/base-zh.pack" "$appex/base-zh.pack"
    "$work/check-pack" mpy "$appex/base-zh.pack" 41943040
    for notice in NOTICE LICENSE CHANGES lock.json wanxiang-lock.json libime-lm-lock.json; do
        if [[ -f "$dist/$notice" ]]; then cp "$dist/$notice" "$appex/IME-$notice"; fi
    done
else
    if [[ "$ime_pack_tier" == "seed" ]]; then
        echo "Warning: missing seed pack $dist/base-zh.pack. Run make ime-build-seed for offline Chinese input (<= 3.0 MiB). English and voice remain available." >&2
    else
        echo "Warning: missing $dist/base-zh.pack. Run make ime-check for offline Chinese input. English and voice remain available." >&2
    fi
fi
if [[ -f "$dist/base-en.pack" ]]; then
    cp "$dist/base-en.pack" "$appex/base-en.pack"
    "$work/check-pack" mpy "$appex/base-en.pack" 16777216
fi
if [[ -f "$dist/assoc-zh.pack" ]]; then
    cp "$dist/assoc-zh.pack" "$appex/assoc-zh.pack"
    "$work/check-pack" mpa "$appex/assoc-zh.pack" 16777216
fi
if [[ -f "$dist/ime-base-manifest.json" && ( -f "$appex/base-zh.pack" || -f "$appex/base-en.pack" || -f "$appex/assoc-zh.pack" ) ]]; then
    cp "$dist/ime-base-manifest.json" "$appex/ime-base-manifest.json"
fi
if [[ ( -f "$appex/base-zh.pack" || -f "$appex/base-en.pack" || -f "$appex/assoc-zh.pack" ) && ( -f "$dist/manifest.json" || "${REQUIRE_IME_PACK:-0}" == 1 ) ]]; then
    python3 - "$appex" "$dist/manifest.json" "${REQUIRE_IME_PACK:-0}" "${IME_NO_ASSOC:-0}" "$ime_pack_tier" <<'PY'
import hashlib, json, pathlib, sys
appex = pathlib.Path(sys.argv[1])
manifest = pathlib.Path(sys.argv[2])
require_pack = sys.argv[3] == '1'
no_assoc = sys.argv[4] in ('1', 'true')
tier = sys.argv[5]
if not manifest.is_file():
    sys.exit(f'Missing IME manifest: {manifest}')
meta = json.loads(manifest.read_text())
files = meta.get('files') if isinstance(meta.get('files'), dict) else {}
base_manifest = appex / 'ime-base-manifest.json'
base_meta = json.loads(base_manifest.read_text()) if base_manifest.is_file() else None
if base_meta is not None:
    if base_meta.get('schema') != 1 or base_meta.get('tier') not in ('seed', 'full'):
        sys.exit(f'Invalid ime-base-manifest.json: schema={base_meta.get("schema")!r} tier={base_meta.get("tier")!r}')
    effective_tier = base_meta['tier']
else:
    if require_pack:
        sys.exit(f'Missing embedded ime-base-manifest.json in {appex}')
    effective_tier = tier

if effective_tier == 'seed':
    limits = {
        'base-zh.pack': 2306867,
        'base-en.pack': 576716,
        'assoc-zh.pack': 262144,
    }
    total_limit = 3 * 1024 * 1024
else:
    limits = {
        'base-zh.pack': 40 * 1024 * 1024,
        'base-en.pack': 16 * 1024 * 1024,
        'assoc-zh.pack': 16 * 1024 * 1024,
    }
    total_limit = None
required = {'base-zh.pack', 'base-en.pack'} if require_pack else set()
if require_pack and not no_assoc:
    required.add('assoc-zh.pack')
total_bytes = 0
verified = {}
for name, limit in limits.items():
    pack = appex / name
    if not pack.is_file():
        if name in required:
            sys.exit(f'Missing required embedded IME pack: {name}')
        continue
    size = pack.stat().st_size
    if size > limit:
        sys.exit(f'{name} exceeds {limit} byte limit')
    sha = hashlib.sha256(pack.read_bytes()).hexdigest()
    verified[name] = (size, sha)
    total_bytes += size
    if name == 'base-zh.pack':
        if (meta.get('format'), meta.get('baseVersion'), meta.get('bytes'), meta.get('sha256')) != (1, 1, size, sha):
            sys.exit('Invalid base-zh.pack manifest or SHA-256')
    entry = files.get(name)
    if entry is not None:
        if entry.get('bytes') != size or entry.get('sha256') != sha:
            sys.exit(f'Manifest mismatch for {name}')
    elif name != 'base-zh.pack' and require_pack:
        sys.exit(f'Manifest missing entry for {name}')
if total_limit is not None and total_bytes > total_limit:
    sys.exit(f'Embedded seed IME packs total {total_bytes} exceeds {total_limit} byte limit')
if base_meta is not None:
    spec_map = {p.get('file'): p for p in base_meta.get('packs', []) if isinstance(p, dict)}
    for name, (size, sha) in verified.items():
        spec = spec_map.get(name)
        if spec is None or spec.get('bytes') != size or spec.get('sha256') != sha:
            sys.exit(f'ime-base-manifest.json mismatch for {name}')
PY
fi
if [[ "$include_watch" == "1" ]]; then
    echo "Building MypelessWatch.app ($watch_bundle_id, companion=$host_bundle_id, version=$app_version/$app_build_number)..."
    watch_derived="$work/watch-derived"
    xcodebuild \
        -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
        -target MypelessWatch \
        -sdk watchos \
        -configuration Release \
        SYMROOT="$watch_derived/build" \
        OBJROOT="$watch_derived/obj" \
        CODE_SIGNING_ALLOWED=NO \
        STRIP_INSTALLED_PRODUCT=YES \
        DEPLOYMENT_POSTPROCESSING=YES \
        STRIP_STYLE=non-global \
        COPY_PHASE_STRIP=YES \
        DEBUG_INFORMATION_FORMAT=dwarf-with-dsym \
        PRODUCT_BUNDLE_IDENTIFIER="$watch_bundle_id" \
        MYPELESS_COMPANION_BUNDLE_ID="$host_bundle_id" \
        MARKETING_VERSION="$app_version" \
        CURRENT_PROJECT_VERSION="$app_build_number" \
        build
    watch_built="$watch_derived/build/Release-watchos/MypelessWatch.app"
    [[ -d "$watch_built" ]] || { echo "Missing built MypelessWatch.app at $watch_built" >&2; exit 1; }
    [[ -f "$watch_built/Assets.car" ]] || { echo "Missing compiled Watch Assets.car in $watch_built" >&2; exit 1; }
    python3 - "$watch_built/Info.plist" "$watch_built/Assets.car" "$watch_bundle_id" "$host_bundle_id" "$app_version" "$app_build_number" <<'PY'
import json, pathlib, plistlib, subprocess, sys
info_path, car_path, want_watch_id, want_host_id, want_version, want_build = sys.argv[1:7]
info = plistlib.loads(pathlib.Path(info_path).read_bytes())
if info.get('CFBundleIdentifier') != want_watch_id:
    sys.exit(f"MypelessWatch.app CFBundleIdentifier mismatch: {info.get('CFBundleIdentifier')!r} != {want_watch_id!r}")
if info.get('WKCompanionAppBundleIdentifier') != want_host_id:
    sys.exit(f"MypelessWatch.app WKCompanionAppBundleIdentifier mismatch: {info.get('WKCompanionAppBundleIdentifier')!r} != {want_host_id!r}")
if info.get('WKApplication') is not True:
    sys.exit(f"MypelessWatch.app missing WKApplication=true: {info.get('WKApplication')!r}")
if info.get('UIDeviceFamily') != [4] or info.get('CFBundleSupportedPlatforms') != ['WatchOS']:
    sys.exit(f"MypelessWatch.app invalid platform/device family: family={info.get('UIDeviceFamily')!r}, platforms={info.get('CFBundleSupportedPlatforms')!r}")
if info.get('CFBundleShortVersionString') != want_version or info.get('CFBundleVersion') != want_build:
    sys.exit(f"MypelessWatch.app version mismatch: {info.get('CFBundleShortVersionString')!r}/{info.get('CFBundleVersion')!r} != {want_version!r}/{want_build!r}")
primary = info.get('CFBundleIcons', {}).get('CFBundlePrimaryIcon', {})
if primary.get('CFBundleIconName') != 'AppIcon':
    sys.exit(f"MypelessWatch.app Info.plist missing CFBundleIcons.CFBundlePrimaryIcon.CFBundleIconName=AppIcon: {info.get('CFBundleIcons')!r}")
if 'CFBundleIconName' in info:
    sys.exit(f"MypelessWatch.app Info.plist should not set redundant top-level CFBundleIconName: {info.get('CFBundleIconName')!r}")
assets = json.loads(subprocess.check_output(['xcrun', 'assetutil', '--info', car_path], text=True))
icons = [a for a in assets if a.get('Name') == 'AppIcon' and a.get('AssetType') == 'Icon Image']
if not icons:
    sys.exit('MypelessWatch.app Assets.car missing AppIcon Icon Image entries')
if any(a.get('Opaque') is not True for a in icons):
    sys.exit('MypelessWatch.app Assets.car contains non-opaque AppIcon image')
found_dims = {(a.get('PixelWidth'), a.get('PixelHeight'), a.get('Scale')) for a in icons}
required_dims = {
    (58, 58, 2),      # companionSettings 29x29@2x
    (87, 87, 3),      # companionSettings 29x29@3x
    (80, 80, 2),      # appLauncher 38mm 40x40@2x
    (88, 88, 2),      # appLauncher 40mm 44x44@2x
    (92, 92, 2),      # appLauncher 41mm 46x46@2x
    (100, 100, 2),    # appLauncher 44mm 50x50@2x
    (102, 102, 2),    # appLauncher 45mm 51x51@2x
    (108, 108, 2),    # appLauncher 49mm 54x54@2x
    (1024, 1024, 1),  # watch-marketing 1024x1024@1x
}
missing_dims = sorted(required_dims - found_dims)
if missing_dims:
    sys.exit(f'MypelessWatch.app Assets.car missing required watchOS AppIcon renditions: {missing_dims}')
multisized_idioms = {a.get('Idiom') for a in assets if a.get('Name') == 'AppIcon' and a.get('AssetType') == 'MultiSized Image'}
if not {'watch', 'marketing'}.issubset(multisized_idioms):
    sys.exit(f'MypelessWatch.app Assets.car missing expected MultiSized Image idioms: {multisized_idioms!r}')
PY
fi
neutral_bundle_id=com.ybbapp.mypeless.remote
if [[ "$channel" == "beta" ]]; then
    neutral_bundle_id=com.ybbapp.mypeless.remote.beta
    export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-X github.com/ybbapp/mypeless/internal/mobileapp.defaultBaseURL=https://mypeless-beta.ybbapp.com -X github.com/ybbapp/mypeless/internal/mobileapp.mobileChannel=beta -X github.com/ybbapp/mypeless/internal/buildinfo.Channel=beta"
fi
export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-checklinkname=0 -X github.com/egoist/mygo.packageIdentifier=${neutral_bundle_id}"
go tool mygo build -platform ios "$work"
ipa=("$work"/out/ios-arm64/*.ipa)
ditto -x -k "${ipa[0]}" "$work/unpacked"
app=("$work"/unpacked/Payload/*.app)
[[ -x "${app[0]}/PlugIns/MypelessKeyboard.appex/MypelessKeyboard" ]] || { echo "Missing embedded keyboard" >&2; exit 1; }
codesign -d --extract-certificates="$work/cert" "${app[0]}"
identity=$(shasum -a 1 "$work/cert0" | awk '{print $1}')
# Sign nested components before the host. Each extension has its own profile.
if [[ -n "$share_profile" ]]; then share_sign "${app[0]}"; fi
if [[ "$include_watch" == "1" ]]; then
    watch_app="${app[0]}/Watch/MypelessWatch.app"
    mkdir -p "${app[0]}/Watch"
    rm -rf "$watch_app"
    ditto --norsrc "$watch_built" "$watch_app"
    xcrun strip -x "$watch_app/MypelessWatch"
    cp "$watch_profile" "$watch_app/embedded.mobileprovision"
    xattr -cr "$watch_app" 2>/dev/null || true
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
if [[ "$include_live_activity" == "1" ]]; then
    live_bundle="${app[0]}/PlugIns/MypelessLiveActivity.appex"
    [[ -x "$live_bundle/MypelessLiveActivity" ]] || { echo "Missing embedded MypelessLiveActivity.appex" >&2; exit 1; }
    security cms -D -i "$live_bundle/embedded.mobileprovision" > "$work/live-profile.plist"
    python3 - "$work/live-profile.plist" "$work/live-entitlements.plist" "$live_activity_bundle_id" "$identity" "$live_bundle/Info.plist" <<'PY'
import hashlib, pathlib, plistlib, sys
profile_path, ent_path, want_id, want_sha1, info_path = sys.argv[1:6]
profile = plistlib.loads(pathlib.Path(profile_path).read_bytes())
ent = dict(profile.get('Entitlements', {}))
app_id = ent.get('application-identifier', '')
if '.' not in app_id or app_id.split('.', 1)[1] != want_id:
    sys.exit(f'Live Activity profile application-identifier ({app_id}) does not match {want_id}')
info = plistlib.loads(pathlib.Path(info_path).read_bytes())
if info.get('CFBundleIdentifier') != want_id:
    sys.exit(f'Live Activity Info.plist CFBundleIdentifier mismatch: {info.get("CFBundleIdentifier")} != {want_id}')
certs = {hashlib.sha1(c).hexdigest().lower() for c in profile.get('DeveloperCertificates', [])}
if want_sha1.lower() not in certs:
    sys.exit(f'Live Activity profile does not include host signing certificate {want_sha1}')
allowed = ent.get('keychain-access-groups', [])
minimal = {
    'application-identifier': app_id,
    'get-task-allow': bool(ent.get('get-task-allow', False)),
}
if 'com.apple.developer.team-identifier' in ent:
    minimal['com.apple.developer.team-identifier'] = ent['com.apple.developer.team-identifier']
if allowed and any(g == app_id or (g.endswith('*') and app_id.startswith(g[:-1])) for g in allowed):
    minimal['keychain-access-groups'] = [app_id]
pathlib.Path(ent_path).write_bytes(plistlib.dumps(minimal))
PY
    codesign --remove-signature "$live_bundle"
    codesign --force --sign "$identity" --entitlements "$work/live-entitlements.plist" --generate-entitlement-der "$live_bundle"
    codesign --verify --strict --deep "$live_bundle"
fi
keyboard="${app[0]}/PlugIns/MypelessKeyboard.appex"
for bundled_pack in base-zh.pack base-en.pack assoc-zh.pack ime-base-manifest.json; do
    if [[ -f "$appex/$bundled_pack" ]]; then cmp "$appex/$bundled_pack" "$keyboard/$bundled_pack"; fi
done
security cms -D -i "${app[0]}/embedded.mobileprovision" > "$work/host.plist"
security cms -D -i "$keyboard/embedded.mobileprovision" > "$work/keyboard.plist"
ime_group=$(python3 - "$storage" "$channel" "$work/host.plist" "$work/keyboard.plist" <<'PY'
import pathlib, plistlib, sys
mode, channel = sys.argv[1:3]
group = 'group.com.ybbapp.mypeless.ime' + ('.beta' if channel == 'beta' else '')
profiles = [plistlib.loads(pathlib.Path(p).read_bytes())['Entitlements'] for p in sys.argv[3:]]
if len({p['application-identifier'].split('.')[0] for p in profiles}) != 1:
    sys.exit('Host and keyboard must share the same AppIdentifierPrefix')
if all(group in p.get('com.apple.security.application-groups', []) for p in profiles):
    if mode != 'keychain':
        print(group)
elif mode == 'group':
    sys.exit('Both profiles must explicitly authorize ' + group)
PY
)
echo "IME storage: ${ime_group:-shared Keychain (48 KiB)}"
for bundle in "$keyboard" "${app[0]}"; do
    codesign -d --entitlements - --xml "$bundle" > "$work/entitlements.plist"
    security cms -D -i "$bundle/embedded.mobileprovision" > "$work/profile.plist"
    python3 - "$work/entitlements.plist" "$work/profile.plist" "$channel" "$ime_group" "$bundle/Info.plist" "$host_bundle_id" "$share_group" <<'PY'
import pathlib, plistlib, sys
path = pathlib.Path(sys.argv[1])
channel = sys.argv[3]
ent = plistlib.loads(path.read_bytes())
app = ent['application-identifier']
prefix = app.split('.')[0]
group_id, info_path, host = sys.argv[4:7]
info_path = pathlib.Path(info_path)
info = plistlib.loads(info_path.read_bytes())
keyboard = info_path.parent.name == 'MypelessKeyboard.appex'
if not keyboard and info_path.parent.suffix != '.app':
    sys.exit('Unexpected bundle in IME signing loop')
expected = host + ('.keyboard' if keyboard else '')
is_beta = host.endswith('.beta')
if is_beta != (channel == 'beta') or app != prefix + '.' + expected or info['CFBundleIdentifier'] != expected:
    sys.exit('Host/keyboard channel or bundle ID mismatch: ' + app)
if host == 'com.ybbapp.mypeless.remote':
    shared = prefix + '.com.ybbapp.mypeless.ime.config'
elif host == 'com.ybbapp.mypeless.remote.beta':
    shared = prefix + '.com.ybbapp.mypeless.ime.config.beta'
else:
    shared = prefix + '.' + host + '.ime.config'
profile = plistlib.loads(pathlib.Path(sys.argv[2]).read_bytes())['Entitlements']
identifier = profile['application-identifier']
if identifier != app and not (identifier.endswith('*') and app.startswith(identifier[:-1])):
    sys.exit('Profile does not authorize ' + app)
key = 'com.apple.security.application-groups'
share = '' if keyboard else sys.argv[7]
if share:
    info['ShareAppGroup'] = share
else:
    info.pop('ShareAppGroup', None)
groups = [g for g in ent.get(key, []) if g not in ('group.com.ybbapp.mypeless.ime', 'group.com.ybbapp.mypeless.ime.beta')]
groups = list(dict.fromkeys(groups + [g for g in (group_id, share) if g]))
if not all(g in profile.get(key, []) for g in groups):
    sys.exit('Profile does not authorize required App Groups')
if groups:
    ent[key] = groups
else:
    ent.pop(key, None)
if group_id:
    info['IMEAppGroup'] = group_id
else:
    info.pop('IMEAppGroup', None)
info_path.write_bytes(plistlib.dumps(info))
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
    codesign -d --entitlements - --xml "$bundle" > "$work/signed.plist"
    python3 - "$work/entitlements.plist" "$work/signed.plist" <<'PY'
import pathlib, plistlib, sys
expected, signed = [plistlib.loads(pathlib.Path(p).read_bytes()) for p in sys.argv[1:]]
for key in ('application-identifier', 'keychain-access-groups', 'com.apple.security.application-groups'):
    if signed.get(key) != expected.get(key):
        sys.exit('Signed entitlement mismatch: ' + key)
PY
done
codesign --verify --strict "$keyboard"
share_verify "${app[0]}"
codesign --verify --strict --deep "${app[0]}"
if [[ "$include_live_activity" == "1" ]]; then
    codesign --verify --strict --deep "${app[0]}/PlugIns/MypelessLiveActivity.appex"
fi
if [[ "$include_watch" == "1" ]]; then
    codesign --verify --strict --deep "${app[0]}/Watch/MypelessWatch.app"
fi
mkdir -p "$(dirname "$output")"
ditto -c -k --norsrc "$work/unpacked" "$output"
echo "$output"
