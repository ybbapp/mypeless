#!/usr/bin/env bash
set -euo pipefail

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

install_app
echo "Start the managed server and download models in Mypeless Settings -> Speech Recognition."
