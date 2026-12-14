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

is_omlx_running() {
  local port="$1"
  local key=""
  [[ -f "$HOME/.omlx/.api_key" ]] && key="$(tr -d '\r\n' < "$HOME/.omlx/.api_key")"
  local hdr=()
  [[ -n "$key" ]] && hdr=(-H "Authorization: Bearer $key")
  local body
  body="$(curl -fsS --max-time 2 "${hdr[@]}" "http://127.0.0.1:${port}/v1/models" 2>/dev/null || true)"
  [[ -z "$body" ]] && return 1
  python3 - "$body" <<'PY' 2>/dev/null
import json, sys
try:
    d = json.loads(sys.argv[1])
except Exception:
    sys.exit(1)
if not isinstance(d, dict) or not isinstance(d.get("data"), list):
    sys.exit(1)
if d.get("object") == "list" or any(isinstance(m, dict) and m.get("owned_by") == "omlx" for m in d["data"]):
    sys.exit(0)
sys.exit(1)
PY
}

ensure_free_port() {
  local port=8000
  if [[ -f "$HOME/.omlx/settings.json" ]]; then
    port="$(python3 -c 'import json,os; d=json.load(open(os.path.expanduser("~/.omlx/settings.json"))); print(d.get("server",{}).get("port",8000))' 2>/dev/null || echo 8000)"
  fi
  if is_omlx_running "$port"; then
    echo "$port"
    return 0
  fi
  # Check if another non-oMLX service is occupying this port.
  if python3 - "$port" <<'PY' 2>/dev/null
import socket, sys
s = socket.socket()
try:
    s.bind(("127.0.0.1", int(sys.argv[1])))
    sys.exit(1)  # port is free
except OSError:
    sys.exit(0)  # port is busy
finally:
    s.close()
PY
  then
    local new_port
    new_port="$(python3 - <<'PY'
import socket
for p in range(8001, 8100):
    s = socket.socket()
    try:
        s.bind(("127.0.0.1", p))
        print(p)
        break
    except OSError:
        pass
    finally:
        s.close()
PY
)"
    if [[ -n "$new_port" ]]; then
      echo "Port ${port} is occupied by another service; configuring oMLX to use port ${new_port}." >&2
      mkdir -p "$HOME/.omlx"
      python3 - "$HOME/.omlx/settings.json" "$new_port" <<'PY'
import json, os, sys
path, port = sys.argv[1], int(sys.argv[2])
data = {}
if os.path.exists(path):
    try:
        data = json.load(open(path))
    except Exception:
        data = {}
srv = data.get("server")
if not isinstance(srv, dict):
    srv = {}
srv["port"] = port
data["server"] = srv
with open(path, "w") as f:
    json.dump(data, f, indent=2)
PY
      port="$new_port"
    fi
  fi
  echo "$port"
}

start_server() {
  local port
  port="$(ensure_free_port)"
  if is_omlx_running "$port"; then
    echo "oMLX server is already running on http://127.0.0.1:${port}/v1"
    return 0
  fi
  local app="/Applications/oMLX.app"
  [[ -d "$app" ]] || app="$HOME/Applications/oMLX.app"
  echo "Launching $app ..."
  open -g -a "$app"
  for _ in $(seq 1 40); do
    if is_omlx_running "$port"; then
      echo "oMLX server is running on http://127.0.0.1:${port}/v1"
      return 0
    fi
    sleep 0.75
  done
  echo "Error: timed out waiting for oMLX server on port ${port}." >&2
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
  local resp
  resp="$(curl -fsS -X POST "${hdr[@]}" \
    -d "{\"repo_id\":\"${REPO_ID}\"}" \
    "http://127.0.0.1:${port}/admin/api/hf/download")"
  if ! python3 - "$resp" <<'PY' 2>/dev/null
import json, sys
d = json.loads(sys.argv[1])
if d.get("success") or (isinstance(d.get("task"), dict) and d["task"].get("task_id")):
    sys.exit(0)
sys.exit(1)
PY
  then
    echo "Error: unexpected response from port ${port} (not an oMLX server)." >&2
    exit 1
  fi
  echo "Download started in oMLX. You can check status in Mypeless Settings -> Speech Recognition."
}

install_app
start_server
download_model
