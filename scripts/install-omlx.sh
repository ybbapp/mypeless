#!/usr/bin/env bash
set -euo pipefail

# Official oMLX local STT installer & configurator for Mypeless (Apple Silicon macOS).
# Usage: ./scripts/install-omlx.sh [hf_repo_id]
# Default model: mlx-community/Qwen3-ASR-1.7B-4bit

REPO_ID="${1:-mlx-community/Qwen3-ASR-1.7B-4bit}"

if [[ "$(uname -s)" != "Darwin" || "$(uname -m)" != "arm64" ]]; then
  echo "Error: oMLX requires macOS on Apple Silicon (arm64)." >&2
  exit 1
fi

install_app() {
  if [[ -d "/Applications/oMLX.app" || -d "$HOME/Applications/oMLX.app" ]]; then
    echo "oMLX.app already installed."
    return 0
  fi
  echo "Fetching latest official oMLX release..."
  local major
  major="$(sw_vers -productVersion | cut -d. -f1)"
  local dmg_url
  dmg_url="$(curl -fsSL -H 'Accept: application/vnd.github+json' \
    https://api.github.com/repos/jundot/omlx/releases/latest | \
    python3 -c '
import json, sys
major = int(sys.argv[1])
assets = json.load(sys.stdin).get("assets", [])
dmgs = [a for a in assets if a.get("name", "").lower().endswith(".dmg")]
if not dmgs:
    sys.exit(1)
pick = None
if major >= 26:
    pick = next((a for a in dmgs if "macos26" in a["name"].lower() or "macos27" in a["name"].lower()), None)
else:
    pick = next((a for a in dmgs if "macos15" in a["name"].lower()), None)
print((pick or dmgs[0])["browser_download_url"])
' "$major")"

  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'hdiutil detach "$tmpdir/mnt" -quiet 2>/dev/null || true; rm -rf "$tmpdir"' EXIT
  local dmg="$tmpdir/oMLX.dmg"
  echo "Downloading $dmg_url ..."
  curl -fL --progress-bar -o "$dmg" "$dmg_url"
  mkdir -p "$tmpdir/mnt"
  hdiutil attach "$dmg" -nobrowse -readonly -mountpoint "$tmpdir/mnt" >/dev/null
  if ditto "$tmpdir/mnt/oMLX.app" "/Applications/oMLX.app" 2>/dev/null; then
    echo "Installed /Applications/oMLX.app"
  else
    mkdir -p "$HOME/Applications"
    ditto "$tmpdir/mnt/oMLX.app" "$HOME/Applications/oMLX.app"
    echo "Installed $HOME/Applications/oMLX.app"
  fi
  hdiutil detach "$tmpdir/mnt" -quiet || true
}

start_server() {
  local app="/Applications/oMLX.app"
  [[ -d "$app" ]] || app="$HOME/Applications/oMLX.app"
  echo "Launching $app ..."
  open -g -a "$app"
  local port=8000
  if [[ -f "$HOME/.omlx/settings.json" ]]; then
    port="$(python3 -c 'import json,os; d=json.load(open(os.path.expanduser("~/.omlx/settings.json"))); print(d.get("server",{}).get("port",8000))' 2>/dev/null || echo 8000)"
  fi
  for _ in $(seq 1 40); do
    local key=""
    [[ -f "$HOME/.omlx/.api_key" ]] && key="$(tr -d '\r\n' < "$HOME/.omlx/.api_key")"
    local hdr=()
    [[ -n "$key" ]] && hdr=(-H "Authorization: Bearer $key")
    if curl -fsS "${hdr[@]}" "http://127.0.0.1:${port}/v1/models" >/dev/null 2>&1; then
      echo "oMLX server is running on http://127.0.0.1:${port}/v1"
      return 0
    fi
    sleep 0.75
  done
  echo "Error: timed out waiting for oMLX server." >&2
  exit 1
}

download_model() {
  [[ -z "$REPO_ID" ]] && return 0
  local port=8000
  if [[ -f "$HOME/.omlx/settings.json" ]]; then
    port="$(python3 -c 'import json,os; d=json.load(open(os.path.expanduser("~/.omlx/settings.json"))); print(d.get("server",{}).get("port",8000))' 2>/dev/null || echo 8000)"
  fi
  local key=""
  [[ -f "$HOME/.omlx/.api_key" ]] && key="$(tr -d '\r\n' < "$HOME/.omlx/.api_key")"
  local hdr=(-H "Content-Type: application/json")
  [[ -n "$key" ]] && hdr+=(-H "Authorization: Bearer $key")
  echo "Triggering model download: $REPO_ID"
  curl -fsS -X POST "${hdr[@]}" \
    -d "{\"repo_id\":\"${REPO_ID}\"}" \
    "http://127.0.0.1:${port}/admin/api/hf/download" >/dev/null
  echo "Download started in oMLX. You can check status in Mypeless Settings -> Speech Recognition."
}

install_app
start_server
download_model
