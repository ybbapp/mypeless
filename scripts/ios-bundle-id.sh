#!/usr/bin/env bash
# Shared iOS Bundle ID resolution helper sourced by scripts/install-ios.sh and
# cmd/mobile/build-ios-keyboard.sh. Compatible with macOS Bash 3.2.
#
# Precedence:
#   1. Explicit IOS_BUNDLE_ID (environment variable or optional local signing env file)
#      -> strictly locked (channel=beta appends/normalizes trailing .beta).
#   2. IOS_TEAM_SCOPED_BUNDLE_ID=1, or detected free Personal Team
#      (isFreeProvisioningTeam=1 in Xcode accounts when IOS_TEAM_SCOPED_BUNDLE_ID != 0)
#      -> automatically derived as com.ybbapp.mypeless.<team_lower>.remote[.beta].
#   3. Default (paid Developer Program team, CI, or IOS_TEAM_SCOPED_BUNDLE_ID=0)
#      -> identifier from cmd/mobile/mygo.json (com.ybbapp.mypeless.remote[.beta]).

_mypeless_read_env_var() {
    local cfg="$1" key="$2"
    awk -v k="$key" '
        /^[[:space:]]*#/ || /^[[:space:]]*$/ { next }
        {
            line = $0
            sub(/^[[:space:]]*(export[[:space:]]+)?/, "", line)
            if (index(line, k "=") == 1) {
                val = substr(line, length(k) + 2)
                sub(/[[:space:]]+$/, "", val)
                if (val ~ /^".*"$/ || val ~ /^'\''.*'\''$/) {
                    val = substr(val, 2, length(val) - 2)
                }
                print val
                exit
            }
        }
    ' "$cfg"
}

ios_signing_env_load() {
    local cfg="${IOS_SIGNING_ENV:-$HOME/.config/mypeless/ios-signing.env}"
    IOS_SIGNING_ENV_LOADED=0
    IOS_BUNDLE_ID_SOURCE=""
    if [[ -n "${IOS_BUNDLE_ID:-}" ]]; then
        IOS_BUNDLE_ID_SOURCE="env"
    fi
    [[ -f "$cfg" ]] || return 0
    IOS_SIGNING_ENV_LOADED=1
    local key val
    for key in IOS_BUNDLE_ID IOS_TEAM_SCOPED_BUNDLE_ID APPLE_TEAM_ID DEVELOPMENT_TEAM; do
        if [[ -z "${!key:-}" ]]; then
            val=$(_mypeless_read_env_var "$cfg" "$key")
            if [[ -n "$val" ]]; then
                printf -v "$key" '%s' "$val"
                if [[ "$key" == "IOS_BUNDLE_ID" ]]; then
                    IOS_BUNDLE_ID_SOURCE="file"
                fi
            fi
        fi
    done
    return 0
}

# Prints "<team_id>\t<is_free>" where is_free is "1", "0", or "unknown".
ios_bundle_lookup_xcode_team() {
    local preferred="${1:-}"
    python3 - "$preferred" <<'PY'
import plistlib, subprocess, sys

preferred = sys.argv[1].strip()
preferred_lower = preferred.lower()

try:
    raw = subprocess.check_output(
        ["defaults", "export", "com.apple.dt.Xcode", "-"],
        stderr=subprocess.DEVNULL,
    )
    data = plistlib.loads(raw)
except Exception:
    if preferred:
        print(f"{preferred}\tunknown")
        sys.exit(0)
    sys.exit(1)

teams = data.get("IDEProvisioningTeamByIdentifier") or {}
entries = []
for _, group in teams.items():
    if isinstance(group, list):
        for entry in group:
            if isinstance(entry, dict):
                tid = str(entry.get("teamID") or "").strip()
                if tid:
                    entries.append((tid, entry.get("isFreeProvisioningTeam")))

if preferred:
    for tid, is_free in entries:
        if tid.lower() == preferred_lower:
            flag = "1" if is_free is True else ("0" if is_free is False else "unknown")
            print(f"{tid}\t{flag}")
            sys.exit(0)
    print(f"{preferred}\tunknown")
    sys.exit(0)

if entries:
    tid, is_free = entries[0]
    flag = "1" if is_free is True else ("0" if is_free is False else "unknown")
    print(f"{tid}\t{flag}")
    sys.exit(0)

sys.exit(1)
PY
}

ios_bundle_resolve_team_id() {
    local preferred="${APPLE_TEAM_ID:-${DEVELOPMENT_TEAM:-}}"
    local row=""
    if ! row=$(ios_bundle_lookup_xcode_team "$preferred"); then
        return 1
    fi
    local tid="" _is_free=""
    IFS=$'\t' read -r tid _is_free <<< "$row"
    if [[ -z "$tid" ]]; then
        return 1
    fi
    printf '%s' "$tid"
}

ios_bundle_validate_id() {
    local id="$1"
    python3 - "$id" <<'PY'
import re, sys
bid = sys.argv[1]
if not bid or "." not in bid or bid.startswith(".") or bid.endswith(".") or ".." in bid:
    sys.exit(f"Error: invalid IOS_BUNDLE_ID={bid!r} (expected reverse-DNS bundle identifier)")
if not re.fullmatch(r"[A-Za-z0-9.-]+", bid):
    sys.exit(f"Error: invalid IOS_BUNDLE_ID={bid!r} (only ASCII letters, digits, dots, and hyphens allowed)")
for suffix in (".keyboard", ".liveactivity", ".watchkitapp"):
    if bid.lower().endswith(suffix):
        sys.exit(f"Error: IOS_BUNDLE_ID={bid!r} must be the host app ID (do not include {suffix})")
PY
}

ios_bundle_derive_team_scoped() {
    local base_id="$1"
    local team_id="$2"
    local channel="$3"
    python3 - "$base_id" "$team_id" "$channel" <<'PY'
import re, sys
base_id, team_id, channel = sys.argv[1], sys.argv[2], sys.argv[3]
team_lower = re.sub(r"[^a-z0-9]+", "", team_id.lower())
if not team_lower:
    sys.exit(f"Error: cannot derive team-scoped Bundle ID from empty/invalid team ID {team_id!r}")
stripped = base_id[:-5] if base_id.endswith(".beta") else base_id
if stripped.endswith(".remote"):
    derived = f"{stripped[:-7]}.{team_lower}.remote"
else:
    derived = f"{stripped}.{team_lower}"
if channel == "beta":
    derived += ".beta"
print(derived)
PY
}

# Resolves and exports:
#   IOS_RESOLVED_BUNDLE_ID
#   IOS_RESOLVED_BUNDLE_ID_REASON
#   IOS_RESOLVED_TEAM_ID
#   IOS_RESOLVED_IS_FREE_TEAM
ios_bundle_resolve() {
    local channel="${1:-stable}"
    local base_id="${2:-}"
    if [[ -z "$base_id" ]]; then
        base_id=$(awk -F'"' '/"identifier"[[:space:]]*:/ { print $4; exit }' cmd/mobile/mygo.json)
    fi
    if [[ -z "$base_id" ]]; then
        echo "Error: failed to read base identifier from cmd/mobile/mygo.json" >&2
        return 1
    fi

    ios_signing_env_load

    local team_scoped_flag="${IOS_TEAM_SCOPED_BUNDLE_ID:-}"
    case "$team_scoped_flag" in
        ""|0|1) ;;
        *)
            echo "Error: invalid IOS_TEAM_SCOPED_BUNDLE_ID=$team_scoped_flag (expected 0 or 1)" >&2
            return 2
            ;;
    esac

    local preferred_team="${APPLE_TEAM_ID:-${DEVELOPMENT_TEAM:-}}"
    local team_row="" team_id="" is_free="unknown"
    if team_row=$(ios_bundle_lookup_xcode_team "$preferred_team" 2>/dev/null); then
        IFS=$'\t' read -r team_id is_free <<< "$team_row"
    fi

    local resolved="" reason=""
    if [[ -n "${IOS_BUNDLE_ID:-}" ]]; then
        ios_bundle_validate_id "$IOS_BUNDLE_ID" || return $?
        if [[ "$channel" == "beta" ]]; then
            resolved="${IOS_BUNDLE_ID%.beta}.beta"
        else
            if [[ "$IOS_BUNDLE_ID" == *.beta ]]; then
                echo "Error: IOS_BUNDLE_ID=$IOS_BUNDLE_ID ends with .beta but CHANNEL=stable (set CHANNEL=beta or remove .beta)" >&2
                return 2
            fi
            resolved="$IOS_BUNDLE_ID"
        fi
        if [[ "$IOS_BUNDLE_ID_SOURCE" == "file" ]]; then
            reason="explicit IOS_BUNDLE_ID from ios-signing.env (locked)"
        else
            reason="explicit IOS_BUNDLE_ID (locked)"
        fi
    elif [[ "$team_scoped_flag" == "1" ]]; then
        if [[ -z "$team_id" ]]; then
            echo "Error: IOS_TEAM_SCOPED_BUNDLE_ID=1 requires APPLE_TEAM_ID, DEVELOPMENT_TEAM, or an Xcode account team." >&2
            return 1
        fi
        resolved=$(ios_bundle_derive_team_scoped "$base_id" "$team_id" "$channel") || return $?
        reason="IOS_TEAM_SCOPED_BUNDLE_ID=1 (team $team_id)"
    elif [[ "$team_scoped_flag" != "0" && "$is_free" == "1" ]]; then
        if [[ -z "$team_id" ]]; then
            echo "Error: detected free Personal Team but failed to determine Team ID." >&2
            return 1
        fi
        resolved=$(ios_bundle_derive_team_scoped "$base_id" "$team_id" "$channel") || return $?
        reason="free Personal Team auto-scoped (team $team_id)"
    else
        if [[ "$channel" == "beta" ]]; then
            resolved="${base_id%.beta}.beta"
        else
            resolved="$base_id"
        fi
        if [[ "$team_scoped_flag" == "0" ]]; then
            reason="default from cmd/mobile/mygo.json (IOS_TEAM_SCOPED_BUNDLE_ID=0)"
        elif [[ "$is_free" == "0" && -n "$team_id" ]]; then
            reason="default from cmd/mobile/mygo.json (paid team $team_id)"
        else
            reason="default from cmd/mobile/mygo.json"
        fi
    fi

    IOS_RESOLVED_BUNDLE_ID="$resolved"
    IOS_RESOLVED_BUNDLE_ID_REASON="$reason"
    IOS_RESOLVED_TEAM_ID="$team_id"
    IOS_RESOLVED_IS_FREE_TEAM="$is_free"
    export IOS_RESOLVED_BUNDLE_ID IOS_RESOLVED_BUNDLE_ID_REASON IOS_RESOLVED_TEAM_ID IOS_RESOLVED_IS_FREE_TEAM
}
