# Mypeless Offline Device Updater

Self-contained, offline-friendly update queue for a dedicated non-dev macOS management host (no git clone, no Go toolchain, no Xcode build required on the management host — only macOS `/usr/bin/python3`, `xcrun devicectl`, and optional `adb`).

Latest **release** or **dev** artifacts (`.ipa`, `.apk`, optional macOS `.zip`) can be pushed from any build machine at any time — target phones/tablets do **not** need to be connected during push. A `LaunchAgent` wakes every 15 minutes and applies pending updates only during **Singapore time (`Asia/Singapore`) 20:00 → next day 10:00 on non-holidays**.

## Files

- `mypeless-update-queue.py` — Standalone Python 3.9+ stdlib-only queue runner (`stage`, `run`, `status`, `install-agent`, `uninstall-agent`).
- `push-to-updater.sh` — Build-machine helper to bootstrap the management host and push `.ipa` / `.apk` / `.zip` artifacts with remote size + SHA-256 verification (prefers `rsync -rzvP` by default; supports `--transport rsync|hc|ssh` with automatic 4 MiB chunked `hc exec -i` fallback on pure-`hc` hosts).
- `offline-updater.env.example` — Sample configuration template (copy locally to `~/.config/mypeless/offline-updater.env`).
- `test_update_queue.py` — Unit test suite (`python3 -m unittest discover -s scripts/offline-updater -v`).

## 1. Management Host Setup (One-Time)

From your build machine (defaults to `--transport rsync`, which uploads files via `rsync -rzvP` and runs remote commands over `ssh`; pass `--transport hc` or `--transport ssh` if preferred):

```bash
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --setup
```

This installs `mypeless-update-queue.py` to `~/.local/bin/mypeless-update-queue.py`, ensures `~/.config/mypeless/` exists (without overwriting any existing config), copies `offline-updater.env.example` as a reference, and installs the 15-minute `LaunchAgent` (`com.ybbapp.mypeless.offline-updater`).

Next, on the management host, create `~/.config/mypeless/offline-updater.env` from the example and fill in your allowlisted device IDs:

```bash
cp ~/.config/mypeless/offline-updater.env.example ~/.config/mypeless/offline-updater.env
# Edit IOS_DEVICES / ANDROID_DEVICES / DEPLOY_DENYLIST
```

> **Safety**: `DEPLOY_DENYLIST` (`fnmatch` globs checked against UDID, CoreDevice ID, serial, and device name) **always** overrides `IOS_DEVICES` / `ANDROID_DEVICES`. Devices not in the allowlist and non-iOS Apple devices (`watchOS`, `tvOS`, `visionOS`) are never touched.

## 2. Pushing Artifacts (`release` or `dev`)

Both `release` and `dev` channels overwrite `current-<platform>.json`, so whichever build was staged most recently becomes the active target. Android installs use `adb install -r -d` to permit seamless switching between `release` and `dev` builds.

```bash
# Push a release build (queued until the next allowed SGT window)
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac \
  --channel release \
  --ipa build/ios-arm64/mypeless-remote.ipa \
  --apk build/android/mypeless-release.apk

# Push a dev build and run immediately (bypassing SGT window/holiday gate)
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac \
  --channel dev \
  --ipa build/ios-arm64/mypeless-remote.ipa \
  --run-now --force

# Use hc for remote commands (still tries rsync -rzvP first with fast non-interactive SSH;
# automatically falls back to 4 MiB chunked 'hc exec -i' on pure-hc hosts without SSH)
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --transport hc \
  --channel release --ipa dist/mypeless-remote.ipa

# Force 4 MiB chunked hc transfer on a pure-hc host (bypassing the rsync probe)
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --transport hc --file-transfer hc \
  --channel release --ipa dist/mypeless-remote.ipa

# Use SSH transport (prefers rsync -rzvP when local rsync is available; falls back to ssh stdin if missing)
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --transport ssh \
  --channel release --ipa dist/mypeless-remote.ipa
```

### Transport & File Transfer Options

| Flag | Values | Default | Behavior |
| --- | --- | --- | --- |
| `--transport` | `rsync`, `hc`, `ssh` | `rsync` | `rsync` and `ssh` execute remote commands via `ssh`; `hc` executes remote commands via `hc exec --on <host>`. |
| `--file-transfer` | `auto`, `rsync`, `hc`, `ssh` | `auto` | `auto` uses `rsync -rzvP` under `--transport rsync`; tries `rsync -rzvP` (with `-e "ssh -o BatchMode=yes -o ConnectTimeout=5"`) then falls back to **4 MiB chunked `hc exec -i`** under `--transport hc`; prefers `rsync -rzvP` and falls back to `ssh` stdin stream only if `rsync` is missing under `--transport ssh`. Explicit `hc` forces chunked `hc exec -i`; explicit `rsync` requires `rsync -rzvP` without fallback. |
| `--rsync-host` | `<host>` or `<user@host>` | `--host` | Optional separate destination host for `rsync` (useful when `--transport hc` uses an `hc` machine name while `rsync` targets an SSH alias). |

- **Why 4 MiB chunked `hc` fallback**: `hc exec -i` enforces an 8 MB stdin limit per invocation. When `push-to-updater.sh` falls back to `hc` (or when `--file-transfer hc` is set), it truncates the remote temp file and streams the payload in 4 MiB chunks (`HC_CHUNK_BYTES`, default `4194304`) via `dd` + `hc exec -i`, supporting arbitrarily large `.ipa` / `.apk` / `.zip` installers.
- **Fail-closed integrity**: Every uploaded file (queue script, example env, and installer artifact) is verified on the remote host for non-zero exact byte size and exact SHA-256 before moving or staging; remote temp files are deleted automatically on any failure.

You can also update the queue script on the management host without reinstalling the LaunchAgent:

```bash
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --sync-script
```

## 3. Singapore Schedule & Holiday Override

By default, `run` only executes when local time in `Asia/Singapore` is:
- **NOT** a Singapore MOM gazetted Public Holiday (built-in 2026–2028 table, including observed Mondays-in-lieu),
- **NOT** a weekend when `SKIP_WEEKENDS="true"` (defaults to `false`), and
- Inside `20:00`–`09:59` (`WINDOW_START_HOUR=20`, `WINDOW_END_HOUR=10`).

To customize holidays or add blackout dates, create `~/.config/mypeless/sg-holidays.txt`:

```text
# Add a custom blackout date
2027-06-15 # company event

# Remove a built-in public holiday if you want updates on that day
!2027-05-01
```

## 4. Inspecting Status & Logs

From the build machine:

```bash
./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --status
```

Or directly on the management host:

```bash
/usr/bin/python3 ~/.local/bin/mypeless-update-queue.py status
/usr/bin/python3 ~/.local/bin/mypeless-update-queue.py status --json
/usr/bin/python3 ~/.local/bin/mypeless-update-queue.py run --dry-run --force
```

Logs are written to `~/Library/Logs/MypelessUpdater/updater.log` (auto-rotated at 2 MiB) and LaunchAgent stdout/stderr to `~/Library/Logs/MypelessUpdater/launchd.log`.

To remove the LaunchAgent:

```bash
/usr/bin/python3 ~/.local/bin/mypeless-update-queue.py uninstall-agent
```
