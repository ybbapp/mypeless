#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
local_queue_script="${script_dir}/mypeless-update-queue.py"
local_example_env="${script_dir}/offline-updater.env.example"

host=""
transport="rsync"
file_transfer="auto"
rsync_host=""
hc_chunk_bytes="${HC_CHUNK_BYTES:-4194304}"
hc_rsync_fallback_active=0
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
  --transport <rsync|hc|ssh>      Remote transport (default: rsync; remote commands via ssh for rsync/ssh or 'hc exec --on <host>' for hc)
  --file-transfer <auto|rsync|hc|ssh>
                                  File upload method (default: auto; prefers 'rsync -rzvP', with 4 MiB chunked 'hc exec -i' fallback under --transport hc)
  --rsync-host <host>             Host/user@host for rsync transfers (default: --host value)
  --remote-script <path>          Remote script path (default: ~/.local/bin/mypeless-update-queue.py)

Artifacts & metadata:
  --channel <release|dev>   Artifact channel (default: release)
  --ipa <path>              Stage an iOS .ipa installer
  --apk <path>              Stage an Android .apk installer
  --macos-zip <path>        Stage a macOS Mypeless.app .zip archive
  --version <ver>           Override version string (optional; auto-detected for .ipa/.apk when possible)
  --build <num>             Override build number (optional; auto-detected for .ipa/.apk when possible)
  --bundle-id <id>          Override bundle/application ID (optional; auto-detected for .ipa/.apk when possible)
  --devices <csv>           Optional comma-separated target device allowlist subset

Actions:
  --setup                   Install queue script, ensure ~/.config/mypeless/, install LaunchAgent
  --sync-script             Update remote queue script without reinstalling LaunchAgent
  --run-now                 Trigger remote queue 'run' after staging
  --force                   Pass '--force' to remote 'run' (bypass SGT window/holiday gate)
  --status                  Print remote queue status
  -h, --help                Show this help message and exit

Examples:
  # One-time management host bootstrap (default rsync -rzvP + ssh):
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --setup

  # Push latest dev iOS & Android builds (queued for next non-holiday SGT 20:00-10:00 window):
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --channel dev \
      --ipa build/ios-arm64/mypeless-remote.ipa \
      --apk build/android/mypeless-release.apk

  # Push via hc (prefers rsync -rzvP when SSH is reachable; auto-falls back to 4 MiB chunked hc exec -i):
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --transport hc --channel release \
      --ipa dist/mypeless-remote.ipa --run-now --force

  # Pure-hc host without SSH (force 4 MiB chunked hc exec -i; chunk size tunable via HC_CHUNK_BYTES):
  ./scripts/offline-updater/push-to-updater.sh --host mgmt-mac --transport hc --file-transfer hc \
      --channel release --ipa dist/mypeless-remote.ipa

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
        --file-transfer)
            require_value "$1" "${2:-}"
            file_transfer="$2"; shift 2 ;;
        --rsync-host)
            require_value "$1" "${2:-}"
            rsync_host="$2"; shift 2 ;;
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
    rsync|hc|ssh) ;;
    *)
        echo "Error: invalid --transport '$transport' (expected 'rsync', 'hc', or 'ssh')" >&2
        exit 2 ;;
esac

case "$file_transfer" in
    auto|rsync|hc|ssh) ;;
    *)
        echo "Error: invalid --file-transfer '$file_transfer' (expected 'auto', 'rsync', 'hc', or 'ssh')" >&2
        exit 2 ;;
esac

if [[ ! "$hc_chunk_bytes" =~ ^[1-9][0-9]*$ ]]; then
    echo "Error: invalid HC_CHUNK_BYTES '$hc_chunk_bytes' (expected positive integer)" >&2
    exit 2
fi

if [[ -z "$rsync_host" ]]; then
    rsync_host="$host"
fi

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
        local rest="${p#"~/"}"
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

cleanup_remote_path() {
    local remote_path="$1"
    [[ -n "$remote_path" ]] || return 0
    local q_path
    q_path="$(printf '%q' "$remote_path")"
    run_remote "rm -f ${q_path}" >/dev/null 2>&1 || true
}

cleanup_remote_dir() {
    local remote_dir="$1"
    [[ -n "$remote_dir" ]] || return 0
    local q_dir
    q_dir="$(printf '%q' "$remote_dir")"
    run_remote "rm -rf ${q_dir}" >/dev/null 2>&1 || true
}

rsync_upload_file() {
    local local_file="$1"
    local remote_tmp="$2"
    local batch_mode="${3:-0}"
    local src_file="$local_file"
    if [[ -L "$src_file" ]]; then
        local resolved=""
        resolved="$(/usr/bin/python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$src_file" 2>/dev/null || true)"
        if [[ -n "$resolved" && -f "$resolved" ]]; then
            src_file="$resolved"
        fi
    fi
    if [[ "$batch_mode" -eq 1 ]]; then
        rsync -rzvP -e "ssh -o BatchMode=yes -o ConnectTimeout=5" -- "$src_file" "${rsync_host}:${remote_tmp}"
    else
        rsync -rzvP -- "$src_file" "${rsync_host}:${remote_tmp}"
    fi
}

ssh_stream_upload_file() {
    local local_file="$1"
    local remote_tmp="$2"
    local remote_sh quoted_sh
    remote_sh="cat > $(printf '%q' "$remote_tmp")"
    quoted_sh="$(printf '%q' "$remote_sh")"
    ssh "$host" "/bin/bash -c ${quoted_sh}" < "$local_file"
}

hc_chunked_upload_file() {
    local local_file="$1"
    local remote_tmp="$2"
    local file_size="$3"
    local label="$4"

    local total_chunks=$(( (file_size + hc_chunk_bytes - 1) / hc_chunk_bytes ))
    if [[ "$total_chunks" -gt 1 ]]; then
        echo "Uploading ${label} via chunked hc exec -i (${total_chunks} chunks, ${hc_chunk_bytes} bytes/chunk)..." >&2
    fi

    # Truncate first so retries or rsync fallbacks never append onto partial data.
    if ! hc exec --on "$host" -- /bin/sh -c ': > "$1"' sh "$remote_tmp"; then
        return 1
    fi

    local chunk_idx=0
    while [[ "$chunk_idx" -lt "$total_chunks" ]]; do
        if ! dd if="$local_file" bs="$hc_chunk_bytes" skip="$chunk_idx" count=1 2>/dev/null \
            | hc exec -i --on "$host" -- /bin/sh -c 'cat >> "$1"' sh "$remote_tmp"; then
            return 1
        fi
        chunk_idx=$((chunk_idx + 1))
    done
    return 0
}

upload_file_to_remote() {
    local local_file="$1"
    local remote_tmp="$2"
    local file_size="$3"
    local label="$4"

    case "$file_transfer" in
        rsync)
            if ! command -v rsync >/dev/null 2>&1; then
                echo "Error: rsync not found in PATH (required for --file-transfer rsync)" >&2
                return 1
            fi
            rsync_upload_file "$local_file" "$remote_tmp" 0
            return $?
            ;;
        hc)
            hc_chunked_upload_file "$local_file" "$remote_tmp" "$file_size" "$label"
            return $?
            ;;
        ssh)
            ssh_stream_upload_file "$local_file" "$remote_tmp"
            return $?
            ;;
        auto)
            case "$transport" in
                rsync)
                    if ! command -v rsync >/dev/null 2>&1; then
                        echo "Error: rsync not found in PATH (required for --transport rsync; pass --transport hc or --transport ssh for another transport)" >&2
                        return 1
                    fi
                    rsync_upload_file "$local_file" "$remote_tmp" 0
                    return $?
                    ;;
                hc)
                    if [[ "$hc_rsync_fallback_active" -eq 0 ]] && command -v rsync >/dev/null 2>&1; then
                        if rsync_upload_file "$local_file" "$remote_tmp" 1; then
                            return 0
                        fi
                        hc_rsync_fallback_active=1
                        echo "Note: rsync transfer to ${rsync_host} failed; falling back to chunked hc exec -i (${hc_chunk_bytes}-byte chunks)." >&2
                    elif [[ "$hc_rsync_fallback_active" -eq 0 ]]; then
                        hc_rsync_fallback_active=1
                        echo "Note: local rsync not found; falling back to chunked hc exec -i (${hc_chunk_bytes}-byte chunks)." >&2
                    fi
                    hc_chunked_upload_file "$local_file" "$remote_tmp" "$file_size" "$label"
                    return $?
                    ;;
                ssh)
                    if command -v rsync >/dev/null 2>&1; then
                        rsync_upload_file "$local_file" "$remote_tmp" 0
                        return $?
                    fi
                    echo "Note: local rsync not found; falling back to ssh stdin stream." >&2
                    ssh_stream_upload_file "$local_file" "$remote_tmp"
                    return $?
                    ;;
            esac
            ;;
    esac
    return 1
}

compute_local_size() {
    local file="$1"
    wc -c < "$file" | tr -d '[:space:]'
}

compute_local_sha256() {
    local file="$1"
    if command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$file" | awk '{print $1}' | tr '[:upper:]' '[:lower:]'
    elif command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$file" | awk '{print $1}' | tr '[:upper:]' '[:lower:]'
    else
        /usr/bin/python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$file"
    fi
}

prepare_local_file_digest() {
    local file="$1"
    local label="$2"
    if [[ ! -f "$file" ]]; then
        echo "Error: ${label} not found: ${file}" >&2
        exit 1
    fi
    local size sha
    size="$(compute_local_size "$file")"
    if [[ -z "$size" || ! "$size" =~ ^[0-9]+$ || "$size" -le 0 ]]; then
        echo "Error: ${label} is empty (0 bytes): ${file}" >&2
        exit 1
    fi
    sha="$(compute_local_sha256 "$file")"
    if [[ -z "$sha" ]]; then
        echo "Error: failed to compute SHA-256 for ${label}: ${file}" >&2
        exit 1
    fi
    printf '%s %s\n' "$size" "$sha"
}

# Emit a remote bash snippet that fails closed unless the uploaded file exists,
# has exact non-zero byte size, and matches expected SHA-256 before moving/staging.
remote_verify_file_script() {
    local var_name="$1"
    local expected_size="$2"
    local expected_sha="$3"
    local label="$4"
    local q_size q_sha q_label
    q_size="$(printf '%q' "$expected_size")"
    q_sha="$(printf '%q' "$expected_sha")"
    q_label="$(printf '%q' "$label")"
    cat <<EOF
verify_label=${q_label}
expected_size=${q_size}
expected_sha=${q_sha}
if [[ ! -f "\$${var_name}" ]]; then
    echo "Error: remote \${verify_label} upload missing: \$${var_name}" >&2
    exit 1
fi
remote_size="\$(wc -c < "\$${var_name}" | tr -d '[:space:]')"
if [[ -z "\$remote_size" || ! "\$remote_size" =~ ^[0-9]+$ || "\$remote_size" -le 0 ]]; then
    echo "Error: remote \${verify_label} upload is empty (0 bytes; expected \${expected_size} bytes)" >&2
    rm -f "\$${var_name}"
    exit 1
fi
if [[ "\$remote_size" != "\$expected_size" ]]; then
    echo "Error: remote \${verify_label} size mismatch (got \${remote_size} bytes, expected \${expected_size} bytes)" >&2
    rm -f "\$${var_name}"
    exit 1
fi
if command -v shasum >/dev/null 2>&1; then
    remote_sha="\$(shasum -a 256 "\$${var_name}" | awk '{print \$1}' | tr '[:upper:]' '[:lower:]')"
elif command -v sha256sum >/dev/null 2>&1; then
    remote_sha="\$(sha256sum "\$${var_name}" | awk '{print \$1}' | tr '[:upper:]' '[:lower:]')"
else
    remote_sha="\$(/usr/bin/python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "\$${var_name}")"
fi
if [[ "\$remote_sha" != "\$expected_sha" ]]; then
    echo "Error: remote \${verify_label} SHA-256 mismatch (got \${remote_sha}, expected \${expected_sha})" >&2
    rm -f "\$${var_name}"
    exit 1
fi
EOF
}

find_local_aapt2() {
    if command -v aapt2 >/dev/null 2>&1; then
        command -v aapt2
        return 0
    fi
    local sdk_dir candidate latest=""
    for sdk_dir in "${ANDROID_HOME:-}" "${ANDROID_SDK_ROOT:-}" "$HOME/Library/Android/sdk"; do
        [[ -n "$sdk_dir" && -d "$sdk_dir/build-tools" ]] || continue
        while IFS= read -r candidate; do
            [[ -x "$candidate" ]] && latest="$candidate"
        done < <(find "$sdk_dir/build-tools" -maxdepth 2 -type f -name aapt2 2>/dev/null | (sort -V 2>/dev/null || sort))
        if [[ -n "$latest" ]]; then
            printf '%s\n' "$latest"
            return 0
        fi
    done
    return 1
}

# Print 3 lines: bundle_id, version, build (each empty if unavailable).
detect_local_apk_metadata() {
    local apk_file="$1"
    local pkg="" ver="" bld=""
    local aapt2_bin=""
    if aapt2_bin="$(find_local_aapt2)"; then
        local pkg_line=""
        pkg_line="$("$aapt2_bin" dump badging "$apk_file" 2>/dev/null | grep -m 1 '^package:' || true)"
        if [[ -n "$pkg_line" ]]; then
            local re_name="name='([^']+)'"
            local re_ver="versionName='([^']+)'"
            local re_code="versionCode='([^']+)'"
            if [[ "$pkg_line" =~ $re_name ]]; then
                pkg="${BASH_REMATCH[1]}"
            fi
            if [[ "$pkg_line" =~ $re_ver ]]; then
                ver="${BASH_REMATCH[1]}"
            fi
            if [[ "$pkg_line" =~ $re_code ]]; then
                bld="${BASH_REMATCH[1]}"
            fi
        fi
    fi

    if [[ -z "$pkg" || -z "$ver" || -z "$bld" ]]; then
        local py_bin=""
        if command -v python3 >/dev/null 2>&1; then
            py_bin="$(command -v python3)"
        elif [[ -x /usr/bin/python3 ]]; then
            py_bin="/usr/bin/python3"
        fi
        if [[ -n "$py_bin" ]]; then
            local py_pkg="" py_ver="" py_bld=""
            {
                IFS= read -r py_pkg || true
                IFS= read -r py_ver || true
                IFS= read -r py_bld || true
            } < <("$py_bin" - "$apk_file" <<'PYEOF' 2>/dev/null || true
import struct, sys, xml.etree.ElementTree as ET, zipfile

def parse_axml(data):
    if len(data) < 8:
        return "", "", ""
    ctype, hdr_size, total_size = struct.unpack_from("<HHI", data, 0)
    if ctype != 0x0003:
        return "", "", ""
    strings, res_ids = [], []
    pos = hdr_size
    pkg = ver = bld = ""
    while pos + 8 <= len(data):
        t, h, sz = struct.unpack_from("<HHI", data, pos)
        if sz < 8 or pos + sz > len(data):
            break
        if t == 0x0001 and h >= 28:
            sc, _, flags, s_start, _ = struct.unpack_from("<IIIII", data, pos + 8)
            is_utf8 = bool(flags & 0x100)
            offsets = struct.unpack_from(f"<{sc}I", data, pos + h)
            base = pos + s_start
            for off in offsets:
                p = base + off
                if p >= pos + sz:
                    strings.append("")
                    continue
                if is_utf8:
                    b0 = data[p]; p += 2 if (b0 & 0x80) else 1
                    b1 = data[p]
                    if b1 & 0x80:
                        blen = ((b1 & 0x7F) << 8) | data[p + 1]; p += 2
                    else:
                        blen = b1; p += 1
                    strings.append(data[p:p + blen].decode("utf-8", errors="replace"))
                else:
                    clen = struct.unpack_from("<H", data, p)[0]; p += 2
                    if clen & 0x8000:
                        clen = ((clen & 0x7FFF) << 16) | struct.unpack_from("<H", data, p)[0]; p += 2
                    strings.append(data[p:p + clen * 2].decode("utf-16le", errors="replace"))
        elif t == 0x0180:
            cnt = (sz - h) // 4
            res_ids = list(struct.unpack_from(f"<{cnt}I", data, pos + h))
        elif t == 0x0102 and pos + 36 <= len(data):
            name_idx = struct.unpack_from("<I", data, pos + 20)[0]
            attr_start, attr_size, attr_cnt = struct.unpack_from("<HHH", data, pos + 24)
            tag = strings[name_idx] if name_idx < len(strings) else ""
            if tag == "manifest":
                abase = pos + h + attr_start
                for i in range(attr_cnt):
                    ap = abase + i * attr_size
                    if ap + 20 > pos + sz:
                        break
                    _, aname_idx, raw_val, _, _, dtype, dval = struct.unpack_from("<IIiHBBI", data, ap)
                    aname = strings[aname_idx] if aname_idx < len(strings) else ""
                    rid = res_ids[aname_idx] if aname_idx < len(res_ids) else 0
                    val = ""
                    if dtype == 0x03 and dval < len(strings):
                        val = strings[dval]
                    elif dtype in (0x10, 0x11):
                        val = str(dval)
                    elif 0 <= raw_val < len(strings):
                        val = strings[raw_val]
                    if aname == "package" and val:
                        pkg = val
                    elif (aname == "versionName" or rid == 0x0101021C) and val:
                        ver = val
                    elif (aname == "versionCode" or rid == 0x0101021B) and val:
                        bld = val
                break
        pos += sz
    return pkg, ver, bld

try:
    with zipfile.ZipFile(sys.argv[1], "r") as zf:
        raw = zf.read("AndroidManifest.xml")
    if raw.lstrip().startswith(b"<"):
        root = ET.fromstring(raw)
        ns = "{http://schemas.android.com/apk/res/android}"
        pkg = root.attrib.get("package", "")
        ver = root.attrib.get(ns + "versionName", root.attrib.get("versionName", ""))
        bld = root.attrib.get(ns + "versionCode", root.attrib.get("versionCode", ""))
    else:
        pkg, ver, bld = parse_axml(raw)
except Exception:
    pkg = ver = bld = ""
print(pkg)
print(ver)
print(bld)
PYEOF
)
            [[ -z "$pkg" && -n "$py_pkg" ]] && pkg="$py_pkg"
            [[ -z "$ver" && -n "$py_ver" ]] && ver="$py_ver"
            [[ -z "$bld" && -n "$py_bld" ]] && bld="$py_bld"
        fi
    fi

    printf '%s\n%s\n%s\n' "$pkg" "$ver" "$bld"
}

remote_script_expr="$(remote_path_expr "$remote_script")"

sync_remote_script() {
    local digest size sha
    digest="$(prepare_local_file_digest "$local_queue_script" "local queue script")"
    read -r size sha <<< "$digest"
    echo "Syncing queue script to ${host}:${remote_script} (${transport}/${file_transfer}, ${size} bytes, sha256=${sha:0:12})..."

    local remote_tmp
    remote_tmp="$(run_remote "set -euo pipefail; dest=${remote_script_expr}; mkdir -p \"\$(dirname \"\$dest\")\"; mktemp \"\$(dirname \"\$dest\")/.mypeless-update-queue.XXXXXX\"")"
    if [[ -z "$remote_tmp" ]]; then
        echo "Error: failed to create remote temp file for queue script on ${host}" >&2
        exit 1
    fi
    if ! upload_file_to_remote "$local_queue_script" "$remote_tmp" "$size" "queue script"; then
        cleanup_remote_path "$remote_tmp"
        exit 1
    fi

    local q_tmp verify_sh remote_sh
    q_tmp="$(printf '%q' "$remote_tmp")"
    verify_sh="$(remote_verify_file_script "tmp" "$size" "$sha" "queue script")"
    remote_sh="$(cat <<EOF
set -euo pipefail
dest=${remote_script_expr}
tmp=${q_tmp}
trap 'rm -f "\$tmp"' EXIT INT TERM
${verify_sh}
chmod 755 "\$tmp"
mv -f "\$tmp" "\$dest"
EOF
)"
    run_remote "$remote_sh"
}

run_remote_setup() {
    sync_remote_script
    if [[ -f "$local_example_env" ]]; then
        local env_digest env_size env_sha remote_tmp q_tmp env_verify_sh example_sh
        env_digest="$(prepare_local_file_digest "$local_example_env" "example env file")"
        read -r env_size env_sha <<< "$env_digest"
        remote_tmp="$(run_remote 'set -euo pipefail; mkdir -p "$HOME/.config/mypeless"; mktemp "$HOME/.config/mypeless/.offline-updater.env.example.XXXXXX"')"
        if [[ -z "$remote_tmp" ]]; then
            echo "Error: failed to create remote temp file for offline-updater.env.example on ${host}" >&2
            exit 1
        fi
        if ! upload_file_to_remote "$local_example_env" "$remote_tmp" "$env_size" "offline-updater.env.example"; then
            cleanup_remote_path "$remote_tmp"
            exit 1
        fi
        q_tmp="$(printf '%q' "$remote_tmp")"
        env_verify_sh="$(remote_verify_file_script "tmp" "$env_size" "$env_sha" "offline-updater.env.example")"
        example_sh="$(cat <<EOF
set -euo pipefail
dest="\$HOME/.config/mypeless/offline-updater.env.example"
tmp=${q_tmp}
trap 'rm -f "\$tmp"' EXIT INT TERM
${env_verify_sh}
mv -f "\$tmp" "\$dest"
EOF
)"
        run_remote "$example_sh"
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

    local digest size sha
    digest="$(prepare_local_file_digest "$local_file" "${platform} artifact")"
    read -r size sha <<< "$digest"

    local base ext
    base="$(basename "$local_file")"
    if [[ "$base" == *.* ]]; then
        ext=".${base##*.}"
    else
        ext="$default_ext"
    fi

    local eff_version="$version_arg"
    local eff_build="$build_arg"
    local eff_bundle_id="$bundle_id_arg"

    if [[ "$platform" == "android" && ( -z "$eff_version" || -z "$eff_build" || -z "$eff_bundle_id" ) ]]; then
        local det_pkg="" det_ver="" det_bld=""
        {
            IFS= read -r det_pkg || true
            IFS= read -r det_ver || true
            IFS= read -r det_bld || true
        } < <(detect_local_apk_metadata "$local_file")
        [[ -z "$eff_bundle_id" && -n "$det_pkg" ]] && eff_bundle_id="$det_pkg"
        [[ -z "$eff_version" && -n "$det_ver" ]] && eff_version="$det_ver"
        [[ -z "$eff_build" && -n "$det_bld" ]] && eff_build="$det_bld"
        if [[ -z "$eff_version" || -z "$eff_build" ]]; then
            echo "Warning: Android APK metadata incomplete (version=${eff_version:-unknown}, build=${eff_build:-0}); pass --version and --build explicitly if needed." >&2
        fi
    fi

    local extra_args=""
    if [[ -n "$eff_version" ]]; then
        extra_args+=" --version $(printf '%q' "$eff_version")"
    fi
    if [[ -n "$eff_build" ]]; then
        extra_args+=" --build $(printf '%q' "$eff_build")"
    fi
    if [[ -n "$eff_bundle_id" ]]; then
        extra_args+=" --bundle-id $(printf '%q' "$eff_bundle_id")"
    fi
    if [[ -n "$devices_arg" ]]; then
        extra_args+=" --target-devices $(printf '%q' "$devices_arg")"
    fi

    local q_platform q_channel q_sha
    q_platform="$(printf '%q' "$platform")"
    q_channel="$(printf '%q' "$channel")"
    q_sha="$(printf '%q' "$sha")"

    echo "Pushing ${platform} (${channel}) ${local_file} [${size} bytes, sha256=${sha:0:12}] to ${host} via ${transport}/${file_transfer}..."

    local remote_tmpdir remote_target
    remote_tmpdir="$(run_remote 'set -euo pipefail; mktemp -d "${TMPDIR:-/tmp}/mypeless-stage.XXXXXX"')"
    if [[ -z "$remote_tmpdir" ]]; then
        echo "Error: failed to create remote staging directory on ${host}" >&2
        exit 1
    fi
    remote_target="${remote_tmpdir}/artifact${ext}"

    if ! upload_file_to_remote "$local_file" "$remote_target" "$size" "${platform} artifact"; then
        cleanup_remote_dir "$remote_tmpdir"
        exit 1
    fi

    local q_tmpdir q_target verify_sh remote_sh
    q_tmpdir="$(printf '%q' "$remote_tmpdir")"
    q_target="$(printf '%q' "$remote_target")"
    verify_sh="$(remote_verify_file_script "target" "$size" "$sha" "${platform} artifact")"

    remote_sh="$(cat <<EOF
set -euo pipefail
tmpdir=${q_tmpdir}
target=${q_target}
trap 'rm -rf "\$tmpdir"' EXIT INT TERM
${verify_sh}
/usr/bin/python3 ${remote_script_expr} stage \
  --platform ${q_platform} \
  --channel ${q_channel} \
  --file "\$target" \
  --sha256 ${q_sha} \
  --move${extra_args}
EOF
)"
    run_remote "$remote_sh"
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
