#!/bin/bash
set -euo pipefail

# Build macOS (signed) + Windows (NSIS Setup + signed auto-update) + optional
# Android artifacts with bounded parallelism, then publish them to GitHub
# Releases. Uploads binaries/installers/archives/deltas first and
# update-<target>.json manifests LAST so live clients never read a manifest
# whose archive URL is not yet available.
cd "$(dirname "$0")/.."
export BUILD_MODE=release

if ! command -v gh >/dev/null 2>&1; then
    echo "Error: gh CLI is required for GitHub Releases publishing." >&2
    exit 1
fi

RELEASE_BUILD_JOBS="${RELEASE_BUILD_JOBS:-2}"
case "$RELEASE_BUILD_JOBS" in
    ''|*[!0-9]*|0)
        echo "Error: invalid RELEASE_BUILD_JOBS=$RELEASE_BUILD_JOBS (expected positive integer)." >&2
        exit 2
        ;;
esac

# Cross-process atomic mkdir lock (compatible with macOS, which ships without flock).
# Prevents concurrent releases or Android/iOS builds from racing on cmd/mobile/.mygo
# or duplicating `mygo native check`.
RELEASE_LOCK_DIR="${RELEASE_LOCK_DIR:-$PWD/build/.release-build.lock}"
RELEASE_LOCK_WAIT_SECONDS="${RELEASE_LOCK_WAIT_SECONDS:-0}"
case "$RELEASE_LOCK_WAIT_SECONDS" in
    ''|*[!0-9]*)
        echo "Error: invalid RELEASE_LOCK_WAIT_SECONDS=$RELEASE_LOCK_WAIT_SECONDS (expected non-negative integer)." >&2
        exit 2
        ;;
esac

lock_owned=0
log_dir=""
notes_file=""
changelog_notes=""
active_pids=()
active_names=()
active_logs=()
active_starts=()

acquire_lock() {
    local lock_dir="$1"
    local wait_secs="${2:-0}"
    local start_ts now_ts pid_file holder_pid empty_retries
    mkdir -p "$(dirname "$lock_dir")"
    start_ts=$(date +%s)
    empty_retries=0
    while true; do
        if mkdir "$lock_dir" 2>/dev/null; then
            printf '%s\n' "$$" > "$lock_dir/pid"
            lock_owned=1
            return 0
        fi
        pid_file="$lock_dir/pid"
        if [[ -f "$pid_file" ]]; then
            holder_pid=$(tr -d '[:space:]' < "$pid_file" 2>/dev/null || true)
            if [[ "$holder_pid" =~ ^[0-9]+$ ]]; then
                empty_retries=0
                if ! kill -0 "$holder_pid" 2>/dev/null; then
                    echo "[lock] Removing stale lock held by dead PID $holder_pid: $lock_dir" >&2
                    rm -rf "$lock_dir"
                    continue
                fi
            else
                empty_retries=$((empty_retries + 1))
                if (( empty_retries >= 10 )); then
                    echo "[lock] Removing corrupted lock without valid PID: $lock_dir" >&2
                    rm -rf "$lock_dir"
                    empty_retries=0
                    continue
                fi
            fi
        else
            empty_retries=$((empty_retries + 1))
            if (( empty_retries >= 20 )); then
                echo "[lock] Removing stale lock without PID file: $lock_dir" >&2
                rm -rf "$lock_dir"
                empty_retries=0
                continue
            fi
        fi

        now_ts=$(date +%s)
        if (( wait_secs > 0 && now_ts - start_ts < wait_secs )); then
            sleep 0.2
            continue
        fi
        holder_pid=$(tr -d '[:space:]' < "$pid_file" 2>/dev/null || true)
        echo "Error: another release build holds lock $lock_dir (PID: ${holder_pid:-unknown})." >&2
        exit 1
    done
}

terminate_active_jobs() {
    local i pid
    if (( ${#active_pids[@]} == 0 )); then
        return 0
    fi
    for i in "${!active_pids[@]}"; do
        pid="${active_pids[$i]}"
        if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
            pkill -TERM -P "$pid" 2>/dev/null || true
            kill -TERM "$pid" 2>/dev/null || true
        fi
    done
    sleep 0.2
    for i in "${!active_pids[@]}"; do
        pid="${active_pids[$i]}"
        if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
            pkill -KILL -P "$pid" 2>/dev/null || true
            kill -KILL "$pid" 2>/dev/null || true
        fi
        wait "$pid" 2>/dev/null || true
    done
    active_pids=()
    active_names=()
    active_logs=()
    active_starts=()
}

cleanup() {
    local exit_code=$?
    trap - EXIT INT TERM
    if (( exit_code != 0 )); then
        terminate_active_jobs
    fi
    if [[ -n "$notes_file" ]]; then rm -f "$notes_file"; fi
    if [[ -n "$changelog_notes" ]]; then rm -f "$changelog_notes"; fi
    if [[ -n "$log_dir" && -d "$log_dir" ]]; then rm -rf "$log_dir"; fi
    if (( lock_owned == 1 )); then
        rm -rf "$RELEASE_LOCK_DIR"
        lock_owned=0
    fi
    exit "$exit_code"
}

on_signal() {
    terminate_active_jobs
    exit 130
}

trap cleanup EXIT
trap on_signal INT TERM

acquire_lock "$RELEASE_LOCK_DIR" "$RELEASE_LOCK_WAIT_SECONDS"

version=$(plutil -extract version raw mygo.json)
arch=$(go env GOHOSTARCH)
tag="v${version}"

if [[ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
    updater_key_file="${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/update-keys/mygo-update.key"
    if [[ -f "$updater_key_file" ]]; then
        MYGO_UPDATER_PRIVATE_KEY=$(tr -d '[:space:]' < "$updater_key_file")
        export MYGO_UPDATER_PRIVATE_KEY
    fi
fi

ime_full_dist="${IME_FULL_DIST:-$HOME/Library/Caches/mypeless/ime/v2}"
ime_seed_dist="${IME_SEED_DIST:-$ime_full_dist/seed}"
ime_base_manifest="$ime_full_dist/ime-base-manifest.json"
ime_pack_assets=(
    "$ime_full_dist/base-zh.pack"
    "$ime_full_dist/base-en.pack"
    "$ime_full_dist/assoc-zh.pack"
)

if [[ ! -f "$ime_base_manifest" ]]; then
    echo "Error: missing full IME base manifest: $ime_base_manifest. Run 'make ime-build-all' first." >&2
    exit 1
fi
if [[ ! -f "$ime_seed_dist/ime-base-manifest.json" || ! -f "$ime_seed_dist/base-zh.pack" ]]; then
    echo "Error: missing seed IME packs in $ime_seed_dist. Run 'make ime-build-all' first." >&2
    exit 1
fi
ime_optional_files=$(python3 - "$ime_full_dist" "$ime_seed_dist" <<'PY'
import hashlib, json, pathlib, sys

def is_hex_sha256(val) -> bool:
    return isinstance(val, str) and len(val) == 64 and all(c in '0123456789abcdef' for c in val)

def verify_pack_file(dist: pathlib.Path, manifest_path: pathlib.Path, spec: dict, pid: str, fname: str, fmt: str, magic: bytes, min_bytes: int, max_bytes: int) -> int:
    if spec.get('file') != fname or spec.get('format') != fmt:
        sys.exit(f'Error: {manifest_path} invalid entry for {pid}: {spec!r}')
    want_path = f'/api/compute/ime/packs/{fname}'
    if spec.get('path') not in (None, '', want_path):
        sys.exit(f'Error: {manifest_path} invalid path for {pid}: {spec.get("path")!r}')
    want_bytes = spec.get('bytes')
    if not isinstance(want_bytes, int) or isinstance(want_bytes, bool) or want_bytes < min_bytes or want_bytes > max_bytes:
        sys.exit(f'Error: {manifest_path} invalid bytes for {pid}: {want_bytes!r}')
    want_sha = spec.get('sha256')
    if not is_hex_sha256(want_sha):
        sys.exit(f'Error: {manifest_path} invalid sha256 for {pid}: {want_sha!r}')
    p = dist / fname
    if not p.is_file() or p.is_symlink():
        sys.exit(f'Error: missing IME pack {p}. Run make ime-build-all first.')
    if p.stat().st_size != want_bytes:
        sys.exit(f'Error: byte size mismatch for {p} against {manifest_path}')
    h = hashlib.sha256()
    header = bytearray()
    total_read = 0
    with p.open('rb') as fh:
        while True:
            chunk = fh.read(65536)
            if not chunk:
                break
            if len(header) < 4:
                header.extend(chunk[: 4 - len(header)])
            total_read += len(chunk)
            h.update(chunk)
    if bytes(header) != magic:
        sys.exit(f'Error: invalid magic for {p}: {bytes(header)!r}')
    if total_read != want_bytes or h.hexdigest() != want_sha:
        sys.exit(f'Error: SHA-256 or byte mismatch for {p} against {manifest_path}')
    return total_read

def verify_dir(dist: pathlib.Path, want_tier: str, total_limit=None):
    manifest_path = dist / 'ime-base-manifest.json'
    if not manifest_path.is_file():
        sys.exit(f'Error: missing {manifest_path}. Run make ime-build-all first.')
    meta = json.loads(manifest_path.read_text())
    if meta.get('schema') != 1 or meta.get('tier') != want_tier or not isinstance(meta.get('version'), str) or not meta['version']:
        sys.exit(f'Error: invalid {manifest_path}: schema={meta.get("schema")!r}, tier={meta.get("tier")!r}, version={meta.get("version")!r}')
    packs = meta.get('packs')
    if not isinstance(packs, list):
        sys.exit(f'Error: invalid packs list in {manifest_path}')
    expected = [
        ('base-zh', 'base-zh.pack', 'mpy1', b'MPY1', 96, 48 * 1024 * 1024),
        ('base-en', 'base-en.pack', 'mpy1', b'MPY1', 96, 16 * 1024 * 1024),
        ('assoc-zh', 'assoc-zh.pack', 'mpa1', b'MPA1', 64, 16 * 1024 * 1024),
    ]
    if len(packs) != len(expected):
        sys.exit(f'Error: {manifest_path} packs[] must contain exactly {len(expected)} entries, got {len(packs)}')
    by_id = {}
    for p in packs:
        if not isinstance(p, dict) or not isinstance(p.get('id'), str):
            sys.exit(f'Error: malformed pack entry in {manifest_path}: {p!r}')
        if p['id'] in by_id:
            sys.exit(f'Error: duplicate pack id {p["id"]!r} in {manifest_path}')
        by_id[p['id']] = p
    total = 0
    for pid, fname, fmt, magic, min_b, max_b in expected:
        spec = by_id.get(pid)
        if spec is None:
            sys.exit(f'Error: {manifest_path} missing pack id={pid}. Run make ime-build-all first.')
        total += verify_pack_file(dist, manifest_path, spec, pid, fname, fmt, magic, min_b, max_b)

    optional_catalog = {
        'lm-zh': ('lm-zh.pack', 'mlm1', b'MLM1', 64, 68 * 1024 * 1024),
    }
    verified_optional = []
    optional_packs = meta.get('optional_packs')
    if optional_packs is not None:
        if not isinstance(optional_packs, list):
            sys.exit(f'Error: invalid optional_packs list in {manifest_path}')
        if want_tier == 'seed' and len(optional_packs) > 0:
            sys.exit(f'Error: seed manifest {manifest_path} must not contain optional_packs')
        seen_opt = set()
        for spec in optional_packs:
            if not isinstance(spec, dict) or not isinstance(spec.get('id'), str):
                sys.exit(f'Error: malformed optional pack entry in {manifest_path}: {spec!r}')
            pid = spec['id']
            if pid in seen_opt:
                sys.exit(f'Error: duplicate optional pack id {pid!r} in {manifest_path}')
            if pid not in optional_catalog:
                sys.exit(f'Error: unsupported optional pack id {pid!r} in {manifest_path}')
            seen_opt.add(pid)
            fname, fmt, magic, min_b, max_b = optional_catalog[pid]
            verify_pack_file(dist, manifest_path, spec, pid, fname, fmt, magic, min_b, max_b)
            verified_optional.append(fname)

    if total_limit is not None and total > total_limit:
        sys.exit(f'Error: seed IME packs in {dist} total {total} bytes (exceeds {total_limit})')
    return verified_optional

full_optional = verify_dir(pathlib.Path(sys.argv[1]), 'full')
verify_dir(pathlib.Path(sys.argv[2]), 'seed', total_limit=3 * 1024 * 1024)
for fname in full_optional:
    print(fname)
PY
)
if [[ -n "$ime_optional_files" ]]; then
    while IFS= read -r opt_fname; do
        if [[ -n "$opt_fname" ]]; then
            ime_pack_assets+=("$ime_full_dist/$opt_fname")
        fi
    done <<< "$ime_optional_files"
    echo "[ime] Verified full packs ($ime_full_dist; optional: $(printf '%s' "$ime_optional_files" | tr '\n' ' ' | sed 's/ $//')) and seed packs ($ime_seed_dist)."
else
    echo "[ime] Verified full packs ($ime_full_dist; optional: none) and seed packs ($ime_seed_dist)."
fi

log_dir=$(mktemp -d "${TMPDIR:-/tmp}/mypeless-release-logs.XXXXXX")

job_names=("macos" "windows")
android_apk=""
android_manifest=""
if [[ -d "${ANDROID_HOME:-$HOME/Library/Android/sdk}" ]]; then
    job_names+=("android")
    android_apk="build/android/mypeless-remote-${version}.apk"
fi

run_platform_job() {
    local name="$1"
    case "$name" in
        macos)
            # The packager resolves the local identity and enforces explicit notarization.
            BUILD_MODE=release ALLOW_ADHOC_SIGN=0 ./scripts/package-macos.sh
            ;;
        windows)
            BUILD_MODE=release REQUIRE_WIN_INSTALLER=1 ./scripts/build-windows.sh
            ;;
        android)
            BUILD_MODE=release ./scripts/build-android.sh
            ;;
        *)
            echo "Error: unknown build job: $name" >&2
            return 2
            ;;
    esac
}

echo "[build] Building ${#job_names[@]} platform(s) (${job_names[*]}) with RELEASE_BUILD_JOBS=${RELEASE_BUILD_JOBS}..."

total_jobs=${#job_names[@]}
next_idx=0
failed=0
failed_name=""
failed_log=""
failed_rc=0

while (( next_idx < total_jobs || ${#active_pids[@]} > 0 )); do
    while (( failed == 0 && next_idx < total_jobs && ${#active_pids[@]} < RELEASE_BUILD_JOBS )); do
        name="${job_names[$next_idx]}"
        log_file="$log_dir/${name}.log"
        start_sec=$SECONDS
        (
            run_platform_job "$name"
        ) >"$log_file" 2>&1 &
        pid=$!
        active_pids+=("$pid")
        active_names+=("$name")
        active_logs+=("$log_file")
        active_starts+=("$start_sec")
        echo "[build] START ${name} (pid=${pid}, active=${#active_pids[@]}/${RELEASE_BUILD_JOBS}, log=${log_file})"
        next_idx=$((next_idx + 1))
    done

    if (( ${#active_pids[@]} == 0 )); then
        break
    fi

    sleep 0.1

    new_pids=()
    new_names=()
    new_logs=()
    new_starts=()
    for i in "${!active_pids[@]}"; do
        pid="${active_pids[$i]}"
        name="${active_names[$i]}"
        log_file="${active_logs[$i]}"
        start_sec="${active_starts[$i]}"
        if kill -0 "$pid" 2>/dev/null; then
            new_pids+=("$pid")
            new_names+=("$name")
            new_logs+=("$log_file")
            new_starts+=("$start_sec")
        else
            rc=0
            wait "$pid" || rc=$?
            elapsed=$((SECONDS - start_sec))
            if (( rc == 0 )); then
                echo "[build] DONE  ${name} (${elapsed}s)"
            else
                echo "[build] FAIL  ${name} (exit=${rc}, ${elapsed}s)" >&2
                if (( failed == 0 )); then
                    failed=1
                    failed_name="$name"
                    failed_log="$log_file"
                    failed_rc="$rc"
                fi
            fi
        fi
    done
    active_pids=("${new_pids[@]+"${new_pids[@]}"}")
    active_names=("${new_names[@]+"${new_names[@]}"}")
    active_logs=("${new_logs[@]+"${new_logs[@]}"}")
    active_starts=("${new_starts[@]+"${new_starts[@]}"}")

    if (( failed == 1 )); then
        echo "[build] Aborting remaining builds due to ${failed_name} failure..." >&2
        terminate_active_jobs
        echo "===== FAIL LOG: ${failed_name} (exit=${failed_rc}) =====" >&2
        if [[ -f "$failed_log" ]]; then
            cat "$failed_log" >&2
        fi
        echo "===== END FAIL LOG: ${failed_name} =====" >&2
        exit "$failed_rc"
    fi
done

package_dir="build/darwin-${arch}"
zip="$package_dir/mypeless-${version}-${arch}.zip"
dmg="$package_dir/mypeless-${version}-${arch}.dmg"
archive="$package_dir/mypeless-${version}-darwin-${arch}.tar.gz"
manifest="$package_dir/update-darwin-${arch}.json"

win_dir="build/windows-amd64"
win_setup="$win_dir/mypeless-setup-${version}-amd64.exe"
win_archive="$win_dir/mypeless-${version}-windows-amd64.tar.gz"
win_manifest="$win_dir/update-windows-amd64.json"
win_install_ps1="$win_dir/install.ps1"
win_exe="build/mypeless-win.exe"

for required in "$zip" "$archive" "$manifest" "$win_setup" "$win_archive" "$win_manifest" "$win_install_ps1" "$win_exe"; do
    if [[ ! -f "$required" ]]; then
        echo "Error: missing release artifact: $required" >&2
        exit 1
    fi
done

notes_file=$(mktemp)
changelog_notes=$(mktemp)
awk -v ver="$version" '
    $0 ~ "^## (\\[)?v?" ver "(\\]|$| )" { in_sec = 1; next }
    /^## / && in_sec { exit }
    in_sec { print }
' CHANGELOG.md > "$changelog_notes"

if [[ -n "$android_apk" && -f "$android_apk" ]]; then
    if [[ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]]; then
        echo "Error: MYGO_UPDATER_PRIVATE_KEY is required to sign Android update manifest." >&2
        exit 1
    fi
    repo=$(plutil -extract updates.github raw mygo.json)
    apk_name=$(basename "$android_apk")
    android_manifest="build/android/update-android-arm64.json"
    android_url="https://github.com/${repo}/releases/download/${tag}/${apk_name}"
    sign_args=(
        -android
        -manifest "$android_manifest"
        -apk "$android_apk"
        -config mygo.json
        -mobile-config cmd/mobile/mygo.json
        -url "$android_url"
        -target android-arm64
        -attach-manifest "$manifest"
    )
    if [[ -s "$changelog_notes" ]]; then
        sign_args+=(-notes-file "$changelog_notes")
    fi
    go run scripts/sign-update-manifest.go "${sign_args[@]}"
fi

ios_mode=${RELEASE_IOS_UNSIGNED:-auto}
ios_dir=build/ios-arm64
ios_name="mypeless-remote-${version}-unsigned.ipa"
ios_manifest="$ios_dir/update-ios-unsigned.json"
ios_ready=0
case "$ios_mode" in
    0) ;;
    auto|1)
        signed_ipa=${IOS_SIGNED_IPA:-$ios_dir/mypeless-remote-${version}-keyboard.ipa}
        if [[ ! -f "$signed_ipa" && -z "${IOS_SIGNED_IPA:-}" ]]; then
            # Keep private builds and their logs outside the upload directory.
            if (umask 077
                unset MYGO_UPDATER_PRIVATE_KEY
                IOS_OUTPUT_DIR="$log_dir" CHANNEL=stable BUILD_MODE=release IME_PACK_TIER=seed \
                REQUIRE_IME_PACK=1 IME_NO_ASSOC=0 ALLOW_PROVISIONING_UPDATES=0 \
                INCLUDE_WATCH=1 INCLUDE_LIVE_ACTIVITY=1 ./scripts/install-ios.sh --build-only
            ) >/dev/null 2>&1; then
                signed_ipa="$log_dir/mypeless-remote-${version}-keyboard.ipa"
            fi
        fi
        if [[ -f "$signed_ipa" ]]; then
            mkdir -p "$ios_dir"
            repo=$(plutil -extract updates.github raw mygo.json)
            ios_build=$(plutil -extract ios.buildNumber raw cmd/mobile/mygo.json)
            ios_args=(--input "$signed_ipa" --output "$ios_dir/$ios_name" --channel release
                      --version "$version" --build "$ios_build" --allow-missing-optional)
            python3 scripts/ios-unsigned-template.py "${ios_args[@]}"
            python3 scripts/ios-unsigned-template.py "${ios_args[@]}" --verify-only --manifest-out "$log_dir/template.json"
            go run scripts/sign-update-manifest.go -ios-unsigned -ipa "$ios_dir/$ios_name" \
                -template-meta "$log_dir/template.json" -manifest "$ios_manifest" \
                -version "$version" -build "$ios_build" -channel release -tag "$tag" \
                -url "https://github.com/${repo}/releases/download/${tag}/$ios_name"
            ios_ready=1
        elif [[ "$ios_mode" == 1 || -n "${IOS_SIGNED_IPA:-}" ]]; then
            echo 'Error: required signed iOS input unavailable.' >&2
            exit 1
        else
            echo '[ios] Skipping unsigned template, offline input unavailable.'
        fi
        ;;
    *) echo 'Error: RELEASE_IOS_UNSIGNED must be auto, 0 or 1.' >&2; exit 2 ;;
esac

# Verify speech-helper is present inside the update archive when built on macOS 26+ SDK.
if [[ -f "$package_dir/Mypeless.app/Contents/Helpers/mypeless-speech-helper" ]]; then
    if ! tar -tzf "$archive" | grep -q "Contents/Helpers/mypeless-speech-helper"; then
        echo "Error: $archive is missing Contents/Helpers/mypeless-speech-helper" >&2
        exit 1
    fi
fi

if [[ "${NOTARIZE:-0}" == "1" || "${RELEASE_SIGN:-0}" == "1" ]]; then
    app_authority=$(codesign -dvvv "$package_dir/Mypeless.app" 2>&1 | awk -F= '/^Authority=/{print $2; exit}')
    if [[ "$app_authority" != "Developer ID Application:"* ]]; then
        echo "Error: refusing to publish $zip signed with \"$app_authority\" (expected Developer ID Application)." >&2
        exit 1
    fi
    xcrun stapler validate "$package_dir/Mypeless.app"
    spctl -a -vv "$package_dir/Mypeless.app"
    if [[ -f "$dmg" ]]; then
        xcrun stapler validate "$dmg"
        spctl -a -vv --type open "$dmg"
    fi
fi

binary_assets=(
    "$zip"
    "$archive"
    "$win_setup"
    "$win_archive"
    "$win_install_ps1"
    "$win_exe"
    "${ime_pack_assets[@]}"
)
if [[ -f "$dmg" ]]; then
    binary_assets+=("$dmg")
fi
if [[ -n "$android_apk" && -f "$android_apk" ]]; then
    binary_assets+=("$android_apk")
fi
shopt -s nullglob
for delta in "$package_dir"/*.delta "$win_dir"/*.delta; do
    binary_assets+=("$delta")
done
shopt -u nullglob
if [[ -f "build/SHA256SUMS" ]]; then
    binary_assets+=("build/SHA256SUMS")
fi

manifest_assets=(
    "$manifest"
    "$win_manifest"
    "$ime_base_manifest"
)
if [[ -n "$android_manifest" && -f "$android_manifest" ]]; then
    manifest_assets+=("$android_manifest")
fi
if [[ "$ios_ready" == 1 ]]; then
    binary_assets+=("$ios_dir/$ios_name")
    manifest_assets+=("$ios_manifest")
fi

{
    printf '### macOS 安装\n\n'
    printf '下载 `%s` 后解压，将 `Mypeless.app` 拖入「应用程序」。\n\n' "$(basename "$zip")"
    if [[ -s "$changelog_notes" ]]; then
        cat "$changelog_notes"
    else
        printf 'Mypeless %s\n' "$tag"
    fi
} > "$notes_file"

if gh release view "$tag" >/dev/null 2>&1; then
    echo "Updating existing release $tag (uploading binaries first, manifests last)..."
    gh release upload "$tag" "${binary_assets[@]}" --clobber
    gh release upload "$tag" "${manifest_assets[@]}" --clobber
else
    echo "Creating draft release $tag (uploading binaries first, manifests last)..."
    gh release create "$tag" "${binary_assets[@]}" \
        --title "Mypeless ${tag}" \
        --notes-file "$notes_file" \
        --draft
    gh release upload "$tag" "${manifest_assets[@]}" --clobber
    gh release edit "$tag" --draft=false --latest
fi

echo "Published GitHub Release: $tag"
gh release view "$tag" --json tagName,url,assets -q '{tag: .tagName, url: .url, assets: [.assets[].name]}'
