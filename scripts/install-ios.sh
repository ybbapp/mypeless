#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
unset CGO_ENABLED

channel="${CHANNEL:-stable}"
case "$channel" in
    stable|beta) ;;
    *) echo "Error: invalid CHANNEL=$channel (expected stable or beta)" >&2; exit 2 ;;
esac
export CHANNEL="$channel"

include_watch="${INCLUDE_WATCH:-1}"
case "$include_watch" in
    0|1) ;;
    *) echo "Error: invalid INCLUDE_WATCH=$include_watch (expected 0 or 1)" >&2; exit 2 ;;
esac
export INCLUDE_WATCH="$include_watch"

allow_prov_updates="${ALLOW_PROVISIONING_UPDATES:-0}"
case "$allow_prov_updates" in
    0|1) ;;
    *) echo "Error: invalid ALLOW_PROVISIONING_UPDATES=$allow_prov_updates (expected 0 or 1)" >&2; exit 2 ;;
esac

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
        echo "错误：检测到 Mac 当前处于锁屏状态（IOConsoleLocked=true）。为避免 Xcode 签名或 -allowProvisioningUpdates 清空账号清单，已中止操作，请先解锁 Mac 屏幕后重试。" >&2
        exit 1
    fi
}

usage() {
    cat <<EOF
Usage: $0 [--device <name-or-udid>] [--watch-device <udid>] [--no-watch-install] [--build-only] [--no-launch] [--ipa <path>] [-h|--help]

Options:
  --device <name-or-udid>   Target iOS device name or UDID (defaults to connected iOS device)
  --watch-device <udid>     Explicit Apple Watch UDID/CoreDevice ID for direct watchOS install
                            (also configurable via WATCH_DEVICE_UDID; never auto-scans/guesses watches)
  --no-watch-install        Skip direct Apple Watch installation even if --watch-device / WATCH_DEVICE_UDID is set
  --build-only              Build the signed IPA without installing onto any device
  --no-launch               Install without launching the iOS app afterward
  --ipa <path>              Install an existing .ipa instead of building from source
  -h, --help                Show this help message and exit

Environment variables:
  CHANNEL                   stable (default) or beta
  BUILD_MODE                debug (default) or release
  BUILD_TIME                Optional explicit build timestamp (default: YYMMDD-HHMM in debug)
  BUILD_TIME_FORMAT         Optional date(1) format (default: %y%m%d-%H%M)
  INCLUDE_WATCH             1 (default) or 0
  INCLUDE_SHARE             auto (default), 0 or 1 for local builds
  SHARE_PROFILE             Optional explicit .share mobileprovision path
  ALLOW_PROVISIONING_UPDATES 0 (default) or 1
  IOS_BUNDLE_ID             Optional explicit host Bundle ID (locks ID; disables auto-scoping)
  IOS_TEAM_SCOPED_BUNDLE_ID 1 to force com.ybbapp.mypeless.<team>.remote; 0 to disable free-team auto-scoping
  IOS_SIGNING_ENV           Optional local signing config path (default: ~/.config/mypeless/ios-signing.env)
  WATCH_DEVICE_UDID         Explicit Apple Watch UDID for profile lookup and direct watchOS install
  IOS_OUTPUT_DIR            Output directory for built IPA (default: build/ios-arm64)
EOF
}

device_arg=""
watch_device_arg="${WATCH_DEVICE_UDID:-}"
no_watch_install=0
build_only=0
no_launch=0
ipa_arg=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        --device)
            if [[ $# -lt 2 || -z "$2" || "$2" == --* ]]; then
                echo "Error: --device requires a value" >&2
                usage >&2
                exit 2
            fi
            device_arg="$2"; shift 2 ;;
        --watch-device)
            if [[ $# -lt 2 || -z "$2" || "$2" == --* ]]; then
                echo "Error: --watch-device requires a value" >&2
                usage >&2
                exit 2
            fi
            watch_device_arg="$2"; shift 2 ;;
        --watch-device=*)
            watch_device_arg="${1#*=}"
            if [[ -z "$watch_device_arg" ]]; then
                echo "Error: --watch-device requires a value" >&2
                usage >&2
                exit 2
            fi
            shift ;;
        --no-watch-install) no_watch_install=1; shift ;;
        --build-only) build_only=1; shift ;;
        --no-launch) no_launch=1; shift ;;
        --ipa)
            if [[ $# -lt 2 || -z "$2" || "$2" == --* ]]; then
                echo "Error: --ipa requires a value" >&2
                usage >&2
                exit 2
            fi
            ipa_arg="$2"; shift 2 ;;
        -h|--help) usage; exit 0 ;;
        *)
            echo "Error: unknown option: $1" >&2
            usage >&2
            exit 2 ;;
    esac
done

version=$(awk -F'"' '/"version"[[:space:]]*:/ { print $4; exit }' mygo.json)
build_number=$(awk -F'"' '/"buildNumber"[[:space:]]*:/ { print $4; exit }' cmd/mobile/mygo.json)
base_bundle_id=$(awk -F'"' '/"identifier"[[:space:]]*:/ { print $4; exit }' cmd/mobile/mygo.json)
if [[ -z "$version" || -z "$build_number" || -z "$base_bundle_id" ]]; then
    echo "Error: failed to read version/buildNumber/identifier from mygo.json" >&2
    exit 1
fi
# shellcheck source=scripts/build-env.sh
source scripts/build-env.sh "$version"
# shellcheck source=scripts/ios-bundle-id.sh
source scripts/ios-bundle-id.sh
slug="mypeless-remote"
if [[ "$channel" == "beta" ]]; then
    slug="mypeless-remote-beta"
fi
ios_bundle_resolve "$channel" "$base_bundle_id"
bundle_id="$IOS_RESOLVED_BUNDLE_ID"
echo "Using iOS host Bundle ID: $bundle_id ($IOS_RESOLVED_BUNDLE_ID_REASON)"

# Resolve device metadata (deviceType, platform, hardware UDID, name) from devicectl.
# Matches strictly against the exact query provided (never picks arbitrary devices).
resolve_devicectl_device_info() {
    local query="$1"
    if [[ -z "$query" ]]; then
        return 1
    fi
    python3 - "$query" <<'PY'
import json, subprocess, sys
query = sys.argv[1].strip()
if not query:
    sys.exit(1)
query_lower = query.lower()
try:
    raw = subprocess.check_output(
        ["xcrun", "devicectl", "list", "devices", "--json-output", "-"],
        stderr=subprocess.DEVNULL,
        text=True,
    )
    data = json.loads(raw)
except Exception:
    sys.exit(1)

for dev in data.get("result", {}).get("devices", []):
    hp = dev.get("hardwareProperties") or {}
    dp = dev.get("deviceProperties") or {}
    candidates = [
        str(dev.get("identifier") or "").strip(),
        str(hp.get("udid") or "").strip(),
        str(hp.get("serialNumber") or "").strip(),
        str(dp.get("name") or "").strip(),
    ]
    if any(c and c.lower() == query_lower for c in candidates):
        dtype = str(hp.get("deviceType") or "").strip()
        if not dtype:
            ptype = str(hp.get("productType") or "").strip()
            if ptype.startswith("iPhone"):
                dtype = "iPhone"
            elif ptype.startswith("iPad"):
                dtype = "iPad"
            elif ptype.startswith("Watch"):
                dtype = "appleWatch"
        platform = str(hp.get("platform") or "").strip()
        udid = str(hp.get("udid") or "").strip()
        name = str(dp.get("name") or "").strip()
        print(dtype)
        print(platform)
        print(udid)
        print(name)
        sys.exit(0)
sys.exit(1)
PY
}

resolve_watch_profile_udid() {
    local watch_query="$1"
    if [[ -z "$watch_query" ]]; then
        return 0
    fi
    local dev_info=""
    if dev_info=$(resolve_devicectl_device_info "$watch_query"); then
        local _type _platform resolved_udid _name
        {
            IFS= read -r _type
            IFS= read -r _platform
            IFS= read -r resolved_udid
            IFS= read -r _name
        } <<< "$dev_info"
        if [[ -n "$resolved_udid" ]]; then
            printf '%s\n' "$resolved_udid"
            return 0
        fi
    fi
    # ProvisionedDevices in .mobileprovision stores hardware UDIDs, not 36-char CoreDevice UUIDs.
    if [[ ! "$watch_query" =~ ^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$ ]]; then
        printf '%s\n' "$watch_query"
    fi
    return 0
}

validate_watch_bundle() {
    local watch_app="$1"
    local host_bundle_id="$2"
    local expected_version="$3"
    local expected_build="$4"
    local strict_repo_version="$5"
    local watch_hw_udid="$6"
    local verify_dir="$7"

    if [[ ! -d "$watch_app" ]]; then
        echo "Error: Watch bundle not found: $watch_app" >&2
        return 1
    fi
    if [[ ! -f "$watch_app/Info.plist" ]]; then
        echo "Error: Watch Info.plist missing in $watch_app" >&2
        return 1
    fi
    if [[ ! -f "$watch_app/embedded.mobileprovision" ]]; then
        echo "Error: Watch embedded.mobileprovision missing in $watch_app" >&2
        return 1
    fi
    if ! codesign --verify --strict --deep "$watch_app"; then
        echo "Error: Watch bundle code signature verification failed: $watch_app" >&2
        return 1
    fi
    rm -f "$verify_dir"/cert* "$verify_dir/profile.plist"
    if ! codesign -d --extract-certificates="$verify_dir/cert" "$watch_app" >/dev/null 2>&1 || [[ ! -f "$verify_dir/cert0" ]]; then
        echo "Error: failed to extract signing certificate from $watch_app" >&2
        return 1
    fi
    local cert_sha1
    cert_sha1=$(shasum -a 1 "$verify_dir/cert0" | awk '{print $1}')
    if ! security cms -D -i "$watch_app/embedded.mobileprovision" > "$verify_dir/profile.plist" 2>/dev/null; then
        echo "Error: failed to decode Watch embedded.mobileprovision in $watch_app" >&2
        return 1
    fi

    python3 - "$watch_app/Info.plist" "$verify_dir/profile.plist" "$host_bundle_id" "$expected_version" "$expected_build" "$strict_repo_version" "$cert_sha1" "$watch_hw_udid" <<'PY'
import datetime, hashlib, pathlib, plistlib, sys

info_path, profile_path, host_id, want_ver, want_build, strict_ver, cert_sha1, watch_hw_udid = sys.argv[1:9]
want_watch_id = f"{host_id}.watchkitapp"

info = plistlib.loads(pathlib.Path(info_path).read_bytes())
actual_id = str(info.get("CFBundleIdentifier") or "").strip()
if actual_id != want_watch_id:
    sys.exit(f"Error: Watch bundle CFBundleIdentifier mismatch: {actual_id!r} != {want_watch_id!r}")
if info.get("WKApplication") is not True:
    sys.exit(f"Error: Watch bundle missing WKApplication=true: {info.get('WKApplication')!r}")
companion_id = str(info.get("WKCompanionAppBundleIdentifier") or "").strip()
if companion_id != host_id:
    sys.exit(f"Error: Watch bundle WKCompanionAppBundleIdentifier mismatch: {companion_id!r} != {host_id!r}")

actual_ver = str(info.get("CFBundleShortVersionString") or "").strip()
actual_build = str(info.get("CFBundleVersion") or "").strip()
if not actual_ver or not actual_build:
    sys.exit(f"Error: Watch bundle missing CFBundleShortVersionString/CFBundleVersion: version={actual_ver!r}, build={actual_build!r}")
if strict_ver == "1":
    if actual_ver != want_ver or actual_build != want_build:
        sys.exit(f"Error: Watch bundle version mismatch: {actual_ver}/{actual_build} != {want_ver}/{want_build}")

profile = plistlib.loads(pathlib.Path(profile_path).read_bytes())
now = datetime.datetime.now(datetime.timezone.utc)
exp = profile.get("ExpirationDate")
if not exp:
    sys.exit("Error: Watch embedded.mobileprovision missing ExpirationDate")
if exp.tzinfo is None:
    exp = exp.replace(tzinfo=datetime.timezone.utc)
if exp <= now:
    sys.exit(f"Error: Watch embedded.mobileprovision expired at {exp.isoformat()}")

ent = profile.get("Entitlements") or {}
app_id = str(ent.get("application-identifier") or "")
if "." not in app_id or app_id.split(".", 1)[1] != want_watch_id:
    sys.exit(f"Error: Watch embedded.mobileprovision application-identifier ({app_id!r}) does not match {want_watch_id!r}")

certs = profile.get("DeveloperCertificates") or []
cert_sha1s = {hashlib.sha1(c).hexdigest().lower() for c in certs}
if cert_sha1.lower() not in cert_sha1s:
    sys.exit(f"Error: Watch embedded.mobileprovision does not include signing certificate {cert_sha1}")

provisioned = profile.get("ProvisionedDevices") or []
if watch_hw_udid and provisioned:
    provisioned_lower = {str(d).strip().lower() for d in provisioned}
    if watch_hw_udid.strip().lower() not in provisioned_lower:
        sys.exit(
            f"Error: Watch embedded.mobileprovision does not include Apple Watch UDID {watch_hw_udid}. "
            f"Re-run with ALLOW_PROVISIONING_UPDATES=1 WATCH_DEVICE_UDID={watch_hw_udid} to refresh the watchOS profile."
        )

print(actual_id)
print(actual_ver)
print(actual_build)
PY
}

install_watch_app() {
    local watch_target="$1"
    local watch_app="$2"
    local max_attempts=2
    local attempt=1
    while [[ "$attempt" -le "$max_attempts" ]]; do
        if [[ "$attempt" -eq 1 ]]; then
            echo "Installing $(basename "$watch_app") directly onto Apple Watch $watch_target..."
        else
            echo "Retrying direct Apple Watch install (attempt ${attempt}/${max_attempts}) onto $watch_target..."
        fi
        if xcrun devicectl device install app --device "$watch_target" "$watch_app"; then
            return 0
        fi
        if [[ "$attempt" -lt "$max_attempts" ]]; then
            echo "Warning: direct Apple Watch install failed on attempt ${attempt}/${max_attempts}; retrying once in 3s..." >&2
            sleep 3
        fi
        attempt=$((attempt + 1))
    done
    echo "Error: failed to install $(basename "$watch_app") onto Apple Watch $watch_target after ${max_attempts} attempts." >&2
    return 1
}

verify_watch_app_installed() {
    local watch_target="$1"
    local want_bundle_id="$2"
    local want_version="$3"
    local want_build="$4"
    local max_attempts=2
    local attempt=1
    local output=""
    local last_err=""

    while [[ "$attempt" -le "$max_attempts" ]]; do
        if output=$(python3 - "$watch_target" "$want_bundle_id" "$want_version" "$want_build" <<'PY' 2>&1
import json, subprocess, sys

watch_target, want_id, want_ver, want_build = sys.argv[1:5]
proc = subprocess.run(
    [
        "xcrun", "devicectl", "device", "info", "apps",
        "--device", watch_target,
        "--bundle-id", want_id,
        "--json-output", "-",
    ],
    stdout=subprocess.PIPE,
    stderr=subprocess.PIPE,
    text=True,
)
if proc.returncode != 0:
    detail = (proc.stderr or proc.stdout or "").strip()
    sys.exit(f"devicectl device info apps failed (exit {proc.returncode}): {detail}")

try:
    data = json.loads(proc.stdout)
except Exception as exc:
    sys.exit(f"failed to parse devicectl JSON output: {exc}")

apps = (data.get("result") or {}).get("apps") or []
matched = None
for app in apps:
    if str(app.get("bundleIdentifier") or "").strip() == want_id:
        matched = app
        break

if matched is None:
    sys.exit(f"app {want_id} not found on Apple Watch {watch_target}")

got_name = str(matched.get("name") or want_id).strip()
got_ver = str(matched.get("version") or "").strip()
got_build = str(matched.get("bundleVersion") or matched.get("buildVersion") or "").strip()
if got_ver != want_ver or got_build != want_build:
    sys.exit(
        f"installed {want_id} version/buildVersion mismatch on Apple Watch {watch_target}: "
        f"got {got_ver}/{got_build}, expected {want_ver}/{want_build}"
    )

print(
    f"Verified Apple Watch app on {watch_target}: {got_name} ({want_id}) "
    f"version={got_ver} buildVersion={got_build}"
)
PY
        ); then
            printf '%s\n' "$output"
            return 0
        else
            last_err="$output"
        fi
        if [[ "$attempt" -lt "$max_attempts" ]]; then
            sleep 2
        fi
        attempt=$((attempt + 1))
    done

    echo "Error: Apple Watch post-install verification failed: $last_err" >&2
    return 1
}

# Resolve connected iOS device UDID and CoreDevice ID.
resolve_device_udid() {
    local query="$1"
    python3 - "$query" <<'PY'
import json, subprocess, sys
query = sys.argv[1].strip()
raw = subprocess.check_output(["go", "tool", "mygo", "devices", "-json"], text=True)
devices = json.loads(raw)
ios_devices = [d for d in devices if d.get("platform") == "ios" and d.get("kind") == "device"]
if query:
    for d in ios_devices:
        if d.get("id") == query or d.get("name") == query:
            print(d["id"])
            sys.exit(0)
    sys.exit(1)
for d in ios_devices:
    if d.get("state") == "connected":
        print(d["id"])
        sys.exit(0)
sys.exit(1)
PY
}

device_udid=""
if [[ "$build_only" == "0" || -n "$device_arg" ]]; then
    if ! device_udid=$(resolve_device_udid "$device_arg"); then
        echo "Error: no connected iOS test device found. Connect/unlock your iPhone or pass --device <name-or-udid>." >&2
        go tool mygo devices || true
        exit 1
    fi
    echo "Target iOS device UDID: $device_udid"
fi

has_valid_profile() {
    local want_id="$1"
    local want_udid="$2"
    python3 - "$want_id" "$want_udid" <<'PY'
import datetime, glob, os, plistlib, subprocess, sys
want_id, want_udid = sys.argv[1], sys.argv[2]
now = datetime.datetime.now(datetime.timezone.utc)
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
        created = data.get("CreationDate")
        if created is None:
            created = datetime.datetime.min.replace(tzinfo=datetime.timezone.utc)
        elif created.tzinfo is None:
            created = created.replace(tzinfo=datetime.timezone.utc)
        ent = data.get("Entitlements", {})
        app_id = ent.get("application-identifier", "")
        if "." not in app_id:
            continue
        _, suffix = app_id.split(".", 1)
        matched = (suffix == want_id) or (not want_id.endswith((".keyboard", ".liveactivity", ".watchkitapp")) and suffix.endswith("*") and want_id.startswith(suffix[:-1]))
        if not matched:
            continue
        if not ent.get("get-task-allow", False):
            continue
        devs = data.get("ProvisionedDevices", [])
        if want_udid and want_udid not in devs:
            continue
        candidates.append((exp, created, path))
if not candidates:
    sys.exit(1)
candidates.sort(key=lambda item: (item[0], item[1]), reverse=True)
print(candidates[0][2])
sys.exit(0)
PY
}

resolve_team_id() {
    ios_bundle_resolve_team_id
}

refresh_provisioning_profile() {
    local want_id="$1"
    local want_udid="$2"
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
				IPHONEOS_DEPLOYMENT_TARGET = 17.0;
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
    local dest="generic/platform=iOS"
    if [[ -n "$want_udid" ]]; then
        dest="platform=iOS,id=${want_udid}"
    fi
    if ! xcodebuild \
        -project "$tmpdir/App.xcodeproj" \
        -scheme ProvisionBootstrap \
        -configuration Debug \
        -destination "$dest" \
        -allowProvisioningUpdates \
        -allowProvisioningDeviceRegistration \
        CODE_SIGN_STYLE=Automatic \
        DEVELOPMENT_TEAM="$team_id" \
        PRODUCT_BUNDLE_IDENTIFIER="$want_id" \
        build; then
        echo "" >&2
        echo "Hint: If Xcode reported missing/expired Apple ID credentials, open Xcode on this Mac -> Settings -> Accounts -> sign in to your Apple ID (Team $team_id), then re-run this script." >&2
        return 1
    fi
}

refresh_watch_provisioning_profile() {
    local watch_id="$1"
    local companion_id="$2"
    require_unlocked_console
    local team_id
    if ! team_id=$(resolve_team_id); then
        echo "Error: cannot resolve Apple Team ID from APPLE_TEAM_ID or Xcode accounts." >&2
        return 1
    fi
    echo "Refreshing watchOS development provisioning profile for $watch_id (team $team_id)..."
    local tmpdir
    tmpdir=$(mktemp -d)
    trap 'rm -rf "$tmpdir"' RETURN
    xcodebuild \
        -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
        -target MypelessWatch \
        -sdk watchos \
        -configuration Release \
        SYMROOT="$tmpdir/build" \
        OBJROOT="$tmpdir/obj" \
        -allowProvisioningUpdates \
        -allowProvisioningDeviceRegistration \
        CODE_SIGN_STYLE=Automatic \
        DEVELOPMENT_TEAM="$team_id" \
        PRODUCT_BUNDLE_IDENTIFIER="$watch_id" \
        MYPELESS_COMPANION_BUNDLE_ID="$companion_id" \
        MARKETING_VERSION="$version" \
        CURRENT_PROJECT_VERSION="$build_number" \
        build
}

if [[ -n "$ipa_arg" ]]; then
    if [[ ! -f "$ipa_arg" ]]; then
        echo "Error: IPA not found: $ipa_arg" >&2
        exit 1
    fi
    ipa="$ipa_arg"
    ls -lh "$ipa"
else
    if ! profile_path=$(has_valid_profile "$bundle_id" "$device_udid"); then
        refresh_provisioning_profile "$bundle_id" "$device_udid"
        if ! profile_path=$(has_valid_profile "$bundle_id" "$device_udid"); then
            echo "Error: provisioning profile for $bundle_id was not created/refreshed." >&2
            exit 1
        fi
    fi
    echo "Using iOS provisioning profile: $profile_path"

    if ! keyboard_profile=$(has_valid_profile "$bundle_id.keyboard" "$device_udid"); then
        echo "Missing valid development profile for $bundle_id.keyboard. In Xcode, sign the keyboard target with the host team and include the device. No IPA was built." >&2
        exit 1
    fi
    echo "Embedding MypelessKeyboard.appex using $keyboard_profile"
    export SHARE_DEVICE_UDID="$device_udid"
    export INCLUDE_SHARE="${INCLUDE_SHARE:-auto}"
    ipa="${IOS_OUTPUT_DIR:-build/ios-arm64}/${slug}-${version}-keyboard.ipa"
    if [[ "$include_watch" == "1" ]]; then
        watch_bundle_id="${bundle_id}.watchkitapp"
        watch_profile_udid=$(resolve_watch_profile_udid "$watch_device_arg")
        if ! watch_profile=$(has_valid_profile "$watch_bundle_id" "$watch_profile_udid"); then
            if [[ "$allow_prov_updates" == "1" ]]; then
                refresh_watch_provisioning_profile "$watch_bundle_id" "$bundle_id"
                if ! watch_profile=$(has_valid_profile "$watch_bundle_id" "$watch_profile_udid"); then
                    echo "Error: watchOS provisioning profile for $watch_bundle_id was not created/refreshed." >&2
                    exit 1
                fi
            else
                echo "Missing valid watchOS development profile for $watch_bundle_id. Unlock Mac and re-run with ALLOW_PROVISIONING_UPDATES=1 (or sign watchOS target in Xcode), or set INCLUDE_WATCH=0 to build iOS only." >&2
                exit 1
            fi
        fi
        echo "Embedding MypelessWatch.app ($watch_bundle_id) using $watch_profile"
        IOS_BUNDLE_ID="$bundle_id" cmd/mobile/build-ios-keyboard.sh "$profile_path" "$keyboard_profile" "$watch_profile" "$ipa"
    else
        echo "Skipping MypelessWatch.app (INCLUDE_WATCH=0)"
        IOS_BUNDLE_ID="$bundle_id" cmd/mobile/build-ios-keyboard.sh "$profile_path" "$keyboard_profile" "$ipa"
    fi
    if [[ -z "$ipa" || ! -f "$ipa" ]]; then
        echo "Error: missing built iOS .ipa in build/ios-arm64" >&2
        exit 1
    fi
    ls -lh "$ipa"
fi

if [[ "$build_only" == "1" ]]; then
    exit 0
fi

# Extract .app from .ipa and install via devicectl.
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
ditto -xk "$ipa" "$stage"
app_bundle=$(find "$stage/Payload" -maxdepth 1 -name '*.app' | head -n 1)
if [[ -z "$app_bundle" ]]; then
    echo "Error: Payload/*.app not found inside $ipa" >&2
    exit 1
fi
if [[ -n "$ipa_arg" && -f "$app_bundle/Info.plist" ]]; then
    ipa_bundle_id=$(python3 -c 'import pathlib, plistlib, sys; print(str(plistlib.loads(pathlib.Path(sys.argv[1]).read_bytes()).get("CFBundleIdentifier") or "").strip())' "$app_bundle/Info.plist")
    if [[ -n "$ipa_bundle_id" ]]; then
        bundle_id="$ipa_bundle_id"
        echo "Detected IPA host Bundle ID: $bundle_id"
    fi
fi

echo "Installing $(basename "$app_bundle") onto device $device_udid..."
xcrun devicectl device install app --device "$device_udid" "$app_bundle"

watch_app="$app_bundle/Watch/MypelessWatch.app"
if [[ -d "$watch_app" ]]; then
    if [[ "$no_watch_install" == "1" ]]; then
        echo "Skipping direct Apple Watch install (--no-watch-install)."
    else
        ios_device_type="unknown"
        if ios_dev_info=$(resolve_devicectl_device_info "$device_udid"); then
            IFS= read -r ios_device_type <<< "$ios_dev_info"
        fi
        if [[ "$ios_device_type" != "iPhone" ]]; then
            echo "Target iOS device $device_udid is ${ios_device_type:-unknown} (not iPhone); skipping direct Apple Watch install."
        elif [[ -z "$watch_device_arg" ]]; then
            echo "Note: Embedded MypelessWatch.app found, but no Apple Watch target was specified (--watch-device / WATCH_DEVICE_UDID)."
            echo "      Skipping direct Apple Watch install to avoid installing onto an unintended watch."
            echo "      To direct-install MypelessWatch.app onto your paired Apple Watch, re-run with:"
            echo "        $0 --device \"$device_udid\" --watch-device <watch-udid>"
            echo "      (Find your Apple Watch UDID via 'xcrun devicectl list devices', or pass --no-watch-install to skip.)"
        else
            watch_dev_type=""
            watch_dev_platform=""
            watch_hw_udid=""
            watch_dev_name=""
            if watch_dev_info=$(resolve_devicectl_device_info "$watch_device_arg"); then
                {
                    IFS= read -r watch_dev_type
                    IFS= read -r watch_dev_platform
                    IFS= read -r watch_hw_udid
                    IFS= read -r watch_dev_name
                } <<< "$watch_dev_info"
                if [[ "$watch_dev_type" != "appleWatch" && "$watch_dev_platform" != "watchOS" ]]; then
                    echo "Error: Watch target '$watch_device_arg' is ${watch_dev_type:-unknown} (platform=${watch_dev_platform:-unknown}, name=${watch_dev_name:-unknown}), expected an Apple Watch (watchOS)." >&2
                    exit 1
                fi
                echo "Target Apple Watch: ${watch_dev_name:-$watch_device_arg} (UDID: ${watch_hw_udid:-$watch_device_arg})"
            else
                watch_hw_udid=$(resolve_watch_profile_udid "$watch_device_arg")
                echo "Warning: Apple Watch '$watch_device_arg' not currently listed in 'xcrun devicectl list devices'; attempting direct install anyway..." >&2
            fi

            strict_repo_version="1"
            if [[ -n "$ipa_arg" ]]; then
                strict_repo_version="0"
            fi
            watch_verify_dir="$stage/watch-verify"
            mkdir -p "$watch_verify_dir"
            watch_meta=$(validate_watch_bundle "$watch_app" "$bundle_id" "$version" "$build_number" "$strict_repo_version" "$watch_hw_udid" "$watch_verify_dir")
            {
                IFS= read -r validated_watch_id
                IFS= read -r validated_watch_version
                IFS= read -r validated_watch_build
            } <<< "$watch_meta"
            echo "Validated Watch bundle: $validated_watch_id (version=$validated_watch_version, buildVersion=$validated_watch_build)"

            install_watch_app "$watch_device_arg" "$watch_app"
            verify_watch_app_installed "$watch_device_arg" "$validated_watch_id" "$validated_watch_version" "$validated_watch_build"
        fi
    fi
elif [[ -n "$watch_device_arg" && "$no_watch_install" == "0" ]]; then
    echo "No embedded Watch/MypelessWatch.app found in $(basename "$app_bundle"); skipping direct Apple Watch install."
fi

if [[ "$no_launch" == "0" ]]; then
    echo "Launching $bundle_id on device $device_udid..."
    xcrun devicectl device process launch --device "$device_udid" "$bundle_id" || true
fi
