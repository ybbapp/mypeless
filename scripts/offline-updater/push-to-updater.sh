#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
local_queue_script="${script_dir}/mypeless-update-queue.py"
local_example_env="${script_dir}/offline-updater.env.example"

host=""
transport="hc"
channel="release"
ipa_path=""
apk_path=""
macos_zip_path=""
version_arg=""
build_arg=""
bundle_id_arg=""
devices_arg=""
do_setup=0
do_sync_script=0
do_run_now=0
do_force=0
do_status=0
remote_script="~/.local/bin/mypeless-update-queue.py"

usage() {
    cat <<'EOF'
Usage: push-to-updater.sh --host <host> [options]

Push release or dev installers (.ipa / .apk / macOS .zip) to an offline macOS
management host running mypeless-update-queue.py. Devices do NOT need to be
connected at push time.

Required:
  --host <host>             Target management host name or address

Transport & target script:
  --transport <hc|ssh>      Remote transport (default: hc; uses 'hc exec --on <host>')
  --remote-script <path>    Remote script path (default: ~/.local/bin/mypeless-update-queue.py)

Artifacts & metadata:
  --channel <release|dev>   Artifact channel (default: release)
  --ipa <path>              Stage an iOS .ipa installer
  --apk <path>              Stage an Android .apk installer
  --macos-zip <path>        Stage a macOS Mypeless.app .zip archive
  --version <ver>           Override version string (optional; auto-detected for .ipa)
  --build <num>             Override build number (optional; auto-detected for .ipa)
  --bundle-id <id>          Override bundle/application ID (optional; auto-detected for .ipa)
  --devices <csv>           Optional comma-separated target device allowlist subset

Actions:
  --setup                   Install queue script, ensure ~/.config/mypeless/, install LaunchAgent
  --sync-script             Update remote queue script without reinstalling LaunchAgent
  --run-now                 Trigger remote queue 'run' after staging
  --force                   Pass '--force' to remote 'run' (bypass SGT window/holiday gate)
  --status                  Print remote queue status
  -h, --help                Show this help message and exit

Examples:
  # One-time management host bootstrap (via hc):
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --setup

  # Push latest dev iOS & Android builds (queued for next non-holiday SGT 20:00-10:00 window):
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --channel dev \
      --ipa build/ios-arm64/mypeless-remote.ipa \
      --apk build/android/mypeless-release.apk

  # Push a release IPA and run immediately (bypassing schedule gate):
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --channel release \
      --ipa dist/mypeless-remote.ipa --run-now --force

  # Inspect remote queue status over ssh:
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --transport ssh --status
EOF
}

require_value() {
    local flag="$1"
    if [[ $# -lt 2 || -z "$2" ]]; then
        echo "Error: $flag requires a value" >&2
        exit 2
    fi
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --host)
            require_value "$1" "${2:-}"
            host="$2"; shift 2 ;;
        --transport)
            require_value "$1" "${2:-}"
            transport="$2"; shift 2 ;;
        --channel)
            require_value "$1" "${2:-}"
            channel="$2"; shift 2 ;;
        --ipa)
            require_value "$1" "${2:-}"
            ipa_path="$2"; shift 2 ;;
        --apk)
            require_value "$1" "${2:-}"
            apk_path="$2"; shift 2 ;;
        --macos-zip)
            require_value "$1" "${2:-}"
            macos_zip_path="$2"; shift 2 ;;
        --version)
            require_value "$1" "${2:-}"
            version_arg="$2"; shift 2 ;;
        --build)
            require_value "$1" "${2:-}"
            build_arg="$2"; shift 2 ;;
        --bundle-id)
            require_value "$1" "${2:-}"
            bundle_id_arg="$2"; shift 2 ;;
        --devices)
            require_value "$1" "${2:-}"
            devices_arg="$2"; shift 2 ;;
        --remote-script)
            require_value "$1" "${2:-}"
            remote_script="$2"; shift 2 ;;
        --setup)
            do_setup=1; shift ;;
        --sync-script)
            do_sync_script=1; shift ;;
        --run-now)
            do_run_now=1; shift ;;
        --force)
            do_force=1; shift ;;
        --status)
            do_status=1; shift ;;
        -h|--help)
            usage; exit 0 ;;
        *)
            echo "Error: unknown option: $1" >&2
            usage >&2
            exit 2 ;;
    esac
done

if [[ -z "$host" ]]; then
    echo "Error: --host is required" >&2
    usage >&2
    exit 2
fi

case "$transport" in
    hc|ssh) ;;
    *)
        echo "Error: invalid --transport '$transport' (expected 'hc' or 'ssh')" >&2
        exit 2 ;;
esac

case "$channel" in
    release|dev) ;;
    *)
        echo "Error: invalid --channel '$channel' (expected 'release' or 'dev')" >&2
        exit 2 ;;
esac

if [[ $do_setup -eq 0 && $do_sync_script -eq 0 && $do_run_now -eq 0 && $do_status -eq 0 \
      && -z "$ipa_path" && -z "$apk_path" && -z "$macos_zip_path" ]]; then
    echo "Error: nothing to do (specify --setup, --sync-script, --ipa/--apk/--macos-zip, --run-now, or --status)" >&2
    usage >&2
    exit 2
fi

# Format a path safely for remote bash evaluation, preserving leading ~/ expansion.
remote_path_expr() {
    local p="$1"
    if [[ "$p" == "~" ]]; then
        printf '"$HOME"'
    elif [[ "$p" == "~/"* ]]; then
        local rest="${p#~/}"
        printf '"$HOME"/%q' "$rest"
    else
        printf '%q' "$p"
    fi
}

run_remote() {
    local remote_sh="$1"
    if [[ "$transport" == "hc" ]]; then
        hc exec --on "$host" -- /bin/bash -c "$remote_sh"
    else
        local quoted_sh
        quoted_sh="$(printf '%q' "$remote_sh")"
        ssh "$host" "/bin/bash -c ${quoted_sh}"
    fi
}

compute_local_sha256() {
    local file="$1"
    if command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$file" | awk '{print $1}'
    elif command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$file" | awk '{print $1}'
    else
        /usr/bin/python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$file"
    fi
}

remote_script_expr="$(remote_path_expr "$remote_script")"

sync_remote_script() {
    if [[ ! -f "$local_queue_script" ]]; then
        echo "Error: local queue script not found: $local_queue_script" >&2
        exit 1
    fi
    echo "Syncing queue script to ${host}:${remote_script} (${transport})..."
    local remote_sh
    remote_sh="$(cat <<EOF
set -euo pipefail
dest=${remote_script_expr}
mkdir -p "\$(dirname "\$dest")"
tmp="\$(mktemp "\$(dirname "\$dest")/.mypeless-update-queue.XXXXXX")"
trap 'rm -f "\$tmp"' EXIT INT TERM
cat > "\$tmp"
chmod 755 "\$tmp"
mv -f "\$tmp" "\$dest"
EOF
)"
    run_remote "$remote_sh" < "$local_queue_script"
}

run_remote_setup() {
    sync_remote_script
    if [[ -f "$local_example_env" ]]; then
        local example_sh
        example_sh="$(cat <<'EOF'
set -euo pipefail
mkdir -p "$HOME/.config/mypeless"
cat > "$HOME/.config/mypeless/offline-updater.env.example"
EOF
)"
        run_remote "$example_sh" < "$local_example_env"
    else
        run_remote 'set -euo pipefail; mkdir -p "$HOME/.config/mypeless"'
    fi
    echo "Installing LaunchAgent on ${host}..."
    local install_sh
    install_sh="set -euo pipefail; /usr/bin/python3 ${remote_script_expr} install-agent"
    run_remote "$install_sh"
    echo "Setup complete. Ensure ~/.config/mypeless/offline-updater.env is configured on ${host}."
}

push_artifact() {
    local platform="$1"
    local local_file="$2"
    local default_ext="$3"

    if [[ ! -f "$local_file" ]]; then
        echo "Error: ${platform} artifact not found: ${local_file}" >&2
        exit 1
    fi

    local base ext sha
    base="$(basename "$local_file")"
    if [[ "$base" == *.* ]]; then
        ext=".${base##*.}"
    else
        ext="$default_ext"
    fi
    sha="$(compute_local_sha256 "$local_file")"

    local extra_args=""
    if [[ -n "$version_arg" ]]; then
        extra_args+=" --version $(printf '%q' "$version_arg")"
    fi
    if [[ -n "$build_arg" ]]; then
        extra_args+=" --build $(printf '%q' "$build_arg")"
    fi
    if [[ -n "$bundle_id_arg" ]]; then
        extra_args+=" --bundle-id $(printf '%q' "$bundle_id_arg")"
    fi
    if [[ -n "$devices_arg" ]]; then
        extra_args+=" --target-devices $(printf '%q' "$devices_arg")"
    fi

    local q_platform q_channel q_sha q_ext
    q_platform="$(printf '%q' "$platform")"
    q_channel="$(printf '%q' "$channel")"
    q_sha="$(printf '%q' "$sha")"
    q_ext="$(printf '%q' "$ext")"

    echo "Pushing ${platform} (${channel}) ${local_file} [sha256=${sha:0:12}] to ${host} via ${transport}..."
    local remote_sh
    remote_sh="$(cat <<EOF
set -euo pipefail
tmpdir="\$(mktemp -d "\${TMPDIR:-/tmp}/mypeless-stage.XXXXXX")"
trap 'rm -rf "\$tmpdir"' EXIT INT TERM
target="\$tmpdir/artifact${q_ext}"
cat > "\$target"
/usr/bin/python3 ${remote_script_expr} stage \
  --platform ${q_platform} \
  --channel ${q_channel} \
  --file "\$target" \
  --sha256 ${q_sha} \
  --move${extra_args}
EOF
)"
    run_remote "$remote_sh" < "$local_file"
}

if [[ $do_setup -eq 1 ]]; then
    run_remote_setup
elif [[ $do_sync_script -eq 1 ]]; then
    sync_remote_script
fi

if [[ -n "$ipa_path" ]]; then
    push_artifact "ios" "$ipa_path" ".ipa"
fi
if [[ -n "$apk_path" ]]; then
    push_artifact "android" "$apk_path" ".apk"
fi
if [[ -n "$macos_zip_path" ]]; then
    push_artifact "macos" "$macos_zip_path" ".zip"
fi

if [[ $do_run_now -eq 1 ]]; then
    run_args=""
    if [[ $do_force -eq 1 ]]; then
        run_args=" --force"
    fi
    echo "Triggering remote queue run on ${host}..."
    run_remote "set -euo pipefail; /usr/bin/python3 ${remote_script_expr} run${run_args}"
fi

if [[ $do_status -eq 1 ]]; then
    run_remote "set -euo pipefail; /usr/bin/python3 ${remote_script_expr} status"
fi
