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

device_arg=""
build_only=0
no_launch=0
ipa_arg=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        --device) device_arg="$2"; shift 2 ;;
        --build-only) build_only=1; shift ;;
        --no-launch) no_launch=1; shift ;;
        --ipa) ipa_arg="$2"; shift 2 ;;
        *) echo "Usage: $0 [--device <name-or-udid>] [--build-only] [--no-launch] [--ipa <path>]" >&2; exit 2 ;;
    esac
done

version=$(awk -F'"' '/"version"[[:space:]]*:/ { print $4; exit }' mygo.json)
bundle_id=$(awk -F'"' '/"identifier"[[:space:]]*:/ { print $4; exit }' cmd/mobile/mygo.json)
if [[ -z "$version" || -z "$bundle_id" ]]; then
    echo "Error: failed to read version/identifier from mygo.json" >&2
    exit 1
fi
slug="mypeless-remote"
if [[ "$channel" == "beta" ]]; then
    bundle_id="${bundle_id%.beta}.beta"
    slug="mypeless-remote-beta"
fi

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
        matched = (suffix == want_id) or (not want_id.endswith(".keyboard") and suffix.endswith("*") and want_id.startswith(suffix[:-1]))
        if not matched:
            continue
        if not ent.get("get-task-allow", False):
            continue
        devs = data.get("ProvisionedDevices", [])
        if want_udid and want_udid not in devs:
            continue
        print(path)
        sys.exit(0)
sys.exit(1)
PY
}

resolve_team_id() {
    if [[ -n "${APPLE_TEAM_ID:-}" ]]; then
        printf '%s' "$APPLE_TEAM_ID"
        return 0
    fi
    python3 - <<'PY'
import plistlib, subprocess, sys
try:
    raw = subprocess.check_output(["defaults", "export", "com.apple.dt.Xcode", "-"], stderr=subprocess.DEVNULL)
    data = plistlib.loads(raw)
    teams = data.get("IDEProvisioningTeamByIdentifier", {})
    for _, entries in teams.items():
        if isinstance(entries, list):
            for e in entries:
                tid = e.get("teamID")
                if tid:
                    print(tid)
                    sys.exit(0)
except Exception:
    pass
sys.exit(1)
PY
}

refresh_provisioning_profile() {
    local want_id="$1"
    local want_udid="$2"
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
    ipa="${IOS_OUTPUT_DIR:-build/ios-arm64}/${slug}-${version}-keyboard.ipa"
    cmd/mobile/build-ios-keyboard.sh "$profile_path" "$keyboard_profile" "$ipa"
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

echo "Installing $(basename "$app_bundle") onto device $device_udid..."
xcrun devicectl device install app --device "$device_udid" "$app_bundle"

if [[ "$no_launch" == "0" ]]; then
    echo "Launching $bundle_id on device $device_udid..."
    xcrun devicectl device process launch --device "$device_udid" "$bundle_id" || true
fi
