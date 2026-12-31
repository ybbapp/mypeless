#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
unset CGO_ENABLED

channel="${CHANNEL:-stable}"
case "$channel" in
    stable|beta) ;;
    *) echo "Error: invalid CHANNEL=$channel (expected stable or beta)" >&2; exit 2 ;;
esac

install_after=0
# Default is every ABI listed in cmd/mobile/mygo.json (arm64 only). Native
# libraries are stored compressed (extractNativeLibs) so the sideload APK
# is a download, not three uncompressed Go runtimes.
platform="${ANDROID_PLATFORM:-android}"
while [[ $# -gt 0 ]]; do
    case "$1" in
        --install) install_after=1; shift ;;
        --arm64) platform="android/arm64"; shift ;;
        --platform) platform="$2"; shift 2 ;;
        *) echo "Usage: $0 [--arm64] [--platform android|android/arm64] [--install]" >&2; exit 2 ;;
    esac
done

version=$(awk -F'"' '/"version"[[:space:]]*:/ { print $4; exit }' mygo.json)
if [[ -z "$version" ]]; then
    echo "Error: failed to read version from mygo.json" >&2
    exit 1
fi
# shellcheck source=scripts/build-env.sh
source scripts/build-env.sh "$version"

if [[ -z "${JAVA_HOME:-}" ]]; then
    for candidate in \
        "/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home" \
        "/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home" \
        "/opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home"; do
        if [[ -d "$candidate" ]]; then
            JAVA_HOME="$candidate"
            break
        fi
    done
    if [[ -z "${JAVA_HOME:-}" ]] && command -v /usr/libexec/java_home >/dev/null 2>&1; then
        JAVA_HOME=$(/usr/libexec/java_home -v 17+ 2>/dev/null || true)
    fi
fi
if [[ -n "${JAVA_HOME:-}" ]]; then
    export JAVA_HOME
    export PATH="$JAVA_HOME/bin:$PATH"
fi

if [[ -z "${ANDROID_HOME:-}" && -d "$HOME/Library/Android/sdk" ]]; then
    export ANDROID_HOME="$HOME/Library/Android/sdk"
fi
if [[ -z "${ANDROID_HOME:-}" || ! -d "${ANDROID_HOME}" ]]; then
    echo "Error: ANDROID_HOME not found (expected ~/Library/Android/sdk)." >&2
    exit 1
fi
export PATH="$ANDROID_HOME/platform-tools:$PATH"

if [[ -z "${ANDROID_NDK_HOME:-}" ]]; then
    latest_ndk=$(ls -d "$ANDROID_HOME"/ndk/* 2>/dev/null | sort -V | tail -n 1 || true)
    if [[ -n "$latest_ndk" ]]; then
        export ANDROID_NDK_HOME="$latest_ndk"
    fi
fi

# pion/ice -> github.com/wlynxg/anet uses go:linkname net.zoneCache on Android.
export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-checklinkname=0"

ime_pack_tier="${IME_PACK_TIER:-seed}"
case "$ime_pack_tier" in
    seed|full) ;;
    *) echo "Error: invalid IME_PACK_TIER=$ime_pack_tier (expected seed or full)" >&2; exit 2 ;;
esac
if [[ -z "${IME_DIST:-}" ]]; then
    ime_cache="${XDG_CACHE_HOME:-$HOME/.cache}"
    if [[ "$(uname -s)" == Darwin ]]; then ime_cache="$HOME/Library/Caches"; fi
    ime_base_dist="$ime_cache/mypeless/ime/v2"
    if [[ "$ime_pack_tier" == "full" ]]; then
        IME_DIST="$ime_base_dist"
    else
        ime_seed_dist="$ime_base_dist/seed"
        if [[ ! -f "$ime_seed_dist/base-zh.pack" && -f "$ime_base_dist/base-zh.pack" ]]; then
            echo "Seed IME pack missing at $ime_seed_dist; building with make ime-build-seed..." >&2
            if make ime-build-seed IME_SEED_DIST="$ime_seed_dist"; then
                IME_DIST="$ime_seed_dist"
            else
                echo "Warning: make ime-build-seed failed; falling back to full pack at $ime_base_dist." >&2
                IME_DIST="$ime_base_dist"
                ime_pack_tier="full"
            fi
        else
            IME_DIST="$ime_seed_dist"
        fi
    fi
fi
export IME_DIST IME_PACK_TIER="$ime_pack_tier"
echo "Using IME pack dir: $IME_DIST (tier=$ime_pack_tier)"
if [[ "${REQUIRE_IME_PACK:-0}" == 1 ]]; then
    if [[ "$ime_pack_tier" == "seed" ]] && grep -q '^ime-check-seed:' Makefile; then
        make ime-check-seed IME_SEED_DIST="$IME_DIST"
    elif grep -q '^ime-check:' Makefile; then
        make ime-check IME_DIST="$IME_DIST"
    fi
fi
ime_packs_json=""
if [[ "${REQUIRE_IME_PACK:-0}" == 1 || -f "$IME_DIST/base-zh.pack" || -f "$IME_DIST/base-en.pack" || -f "$IME_DIST/assoc-zh.pack" ]]; then
    ime_packs_json=$(python3 - "$IME_DIST" "${REQUIRE_IME_PACK:-0}" "${IME_NO_ASSOC:-0}" "$ime_pack_tier" <<'PY'
import hashlib, json, pathlib, sys
dist = pathlib.Path(sys.argv[1])
require_pack = sys.argv[2] == '1'
no_assoc = sys.argv[3] in ('1', 'true')
tier = sys.argv[4]
base_manifest_path = dist / 'ime-base-manifest.json'
base_meta = json.loads(base_manifest_path.read_bytes()) if base_manifest_path.is_file() else None
if base_meta is not None:
    if base_meta.get('schema') != 1 or base_meta.get('tier') not in ('seed', 'full'):
        sys.exit(f'Invalid {base_manifest_path}: schema={base_meta.get("schema")!r} tier={base_meta.get("tier")!r}')
    effective_tier = base_meta['tier']
else:
    effective_tier = tier

if effective_tier == 'seed':
    limits = {
        'base-zh.pack': (96, 2306867, b'MPY1'),
        'base-en.pack': (96, 576716, b'MPY1'),
        'assoc-zh.pack': (64, 262144, b'MPA1'),
    }
    total_limit = 3 * 1024 * 1024
else:
    limits = {
        'base-zh.pack': (96, 40 * 1024 * 1024, b'MPY1'),
        'base-en.pack': (96, 16 * 1024 * 1024, b'MPY1'),
        'assoc-zh.pack': (64, 16 * 1024 * 1024, b'MPA1'),
    }
    total_limit = None
required = {'base-zh.pack', 'base-en.pack'} if require_pack else set()
if require_pack and not no_assoc:
    required.add('assoc-zh.pack')
verified = {}
total_bytes = 0
manifest = dist / 'manifest.json'
meta = json.loads(manifest.read_bytes()) if manifest.is_file() else None
if require_pack and meta is None:
    sys.exit(f'Missing IME manifest: {manifest}')
files = meta.get('files') if isinstance(meta, dict) and isinstance(meta.get('files'), dict) else {}

for name, (min_sz, max_sz, magic) in limits.items():
    pack = dist / name
    if not pack.is_file():
        if name in required:
            sys.exit(f'Missing required IME pack: {pack}')
        continue
    sz = pack.stat().st_size
    if not (min_sz <= sz <= max_sz):
        sys.exit(f'Invalid IME pack size for {pack}: {sz} (expected {min_sz}..{max_sz})')
    data = pack.read_bytes()
    if data[:4] != magic:
        sys.exit(f'Invalid IME pack magic for {pack}: {data[:4]!r}')
    sha = hashlib.sha256(data).hexdigest()
    verified[name] = sha
    total_bytes += sz
    if name == 'base-zh.pack' and meta is not None:
        expected = dict(format=1, baseVersion=1, bytes=len(data), sha256=sha)
        if any(meta.get(k) != v for k, v in expected.items()):
            sys.exit('IME manifest mismatch for base-zh.pack')
    if meta is not None:
        entry = files.get(name)
        if entry is not None:
            if entry.get('bytes') != len(data) or entry.get('sha256') != sha:
                sys.exit(f'IME manifest mismatch for {name}')
        elif name != 'base-zh.pack' and require_pack:
            sys.exit(f'IME manifest missing entry for {name}')

if total_limit is not None and total_bytes > total_limit:
    sys.exit(f'Seed IME pack total {total_bytes} exceeds limit {total_limit}')

if base_meta is not None:
    spec_map = {p.get('file'): p for p in base_meta.get('packs', []) if isinstance(p, dict)}
    for name, sha in verified.items():
        spec = spec_map.get(name)
        if spec is None:
            sys.exit(f'{base_manifest_path} missing entry for {name}')
        if spec.get('bytes') != (dist / name).stat().st_size or spec.get('sha256') != sha:
            sys.exit(f'{base_manifest_path} mismatch for {name}')
    verified['ime-base-manifest.json'] = hashlib.sha256(base_manifest_path.read_bytes()).hexdigest()
elif require_pack:
    sys.exit(f'Missing {base_manifest_path}')

print(json.dumps(verified))
PY
    )
fi

export MYPELESS_IME_XML="$PWD/internal/mobileapp/android/res/xml/mypeless_ime.xml"
export GRADLE_USER_HOME="$PWD/build/mypeless-gradle"
mkdir -p "$GRADLE_USER_HOME/init.d"
cp internal/mobileapp/android/ime.gradle "$GRADLE_USER_HOME/init.d/mypeless.gradle"

slug="mypeless-remote"
build_target="./cmd/mobile"
if [[ "$channel" == "beta" ]]; then
    slug="mypeless-remote-beta"
    work=$(mktemp -d "$PWD/cmd/mobile/.android-beta.XXXXXX")
    trap 'rm -rf "$work"' EXIT
    ln -s "$PWD/cmd/mobile/main.go" "$work/entry.go"
    python3 - "$work" <<'PY'
import json, pathlib, sys
work = pathlib.Path(sys.argv[1])
root = work.parent
config = json.loads((root / 'mygo.json').read_text())
config['name'] = 'Mypeless Remote Beta'
config['slug'] = 'mypeless-remote-beta'
config['identifier'] = 'com.ybbapp.mypeless.remote.beta'
config['urlSchemes'] = ['mypeless-remote-beta']
config['out'] = str(pathlib.Path('build').resolve())
config['icon'] = str((root / config['icon']).resolve())
(work / 'mygo.json').write_text(json.dumps(config, ensure_ascii=False))
PY
    export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-X github.com/ybbapp/mypeless/internal/mobileapp.defaultBaseURL=https://mypeless-beta.ybbapp.com -X github.com/ybbapp/mypeless/internal/mobileapp.mobileChannel=beta -X github.com/ybbapp/mypeless/internal/buildinfo.Channel=beta"
    build_target="$work"
fi

go tool mygo build -platform "$platform" -version "$version" "$build_target"

android_dir="build/android"
apk="$android_dir/${slug}-${version}.apk"
aab="$android_dir/${slug}-${version}.aab"
if [[ ! -f "$apk" ]]; then
    if [[ "$channel" == "beta" ]]; then
        apk=$(ls "$android_dir"/*beta*.apk 2>/dev/null | head -n 1 || true)
    else
        apk=$(ls "$android_dir"/*.apk 2>/dev/null | head -n 1 || true)
    fi
fi
if [[ -z "$apk" || ! -f "$apk" ]]; then
    echo "Error: missing Android APK in $android_dir" >&2
    exit 1
fi

if [[ -n "$ime_packs_json" && "$ime_packs_json" != "{}" ]]; then
    python3 - "$apk" "$ime_packs_json" <<'PY'
import hashlib, json, sys, zipfile
expected = json.loads(sys.argv[2])
with zipfile.ZipFile(sys.argv[1]) as apk:
    for name, sha in expected.items():
        asset_path = f'assets/ime/{name}'
        item = apk.getinfo(asset_path)
        if name.endswith('.pack') and item.compress_type != zipfile.ZIP_STORED:
            sys.exit(f'APK IME pack {asset_path} must be stored uncompressed')
        if hashlib.sha256(apk.read(item)).hexdigest() != sha:
            sys.exit(f'APK IME asset {asset_path} differs from IME_DIST')
PY
fi

# Optionally re-sign with persistent local release keystore (never committed to git).
signing_dir="${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/android"
signing_env="$signing_dir/signing.env"
if [[ -f "$signing_env" ]]; then
    # shellcheck disable=SC1090
    source "$signing_env"
fi
if [[ -n "${MYGO_ANDROID_KEYSTORE_PATH:-}" && -f "${MYGO_ANDROID_KEYSTORE_PATH}" && -n "${MYGO_ANDROID_KEYSTORE_PASSWORD:-}" ]]; then
    apksigner=$(ls "$ANDROID_HOME"/build-tools/*/apksigner 2>/dev/null | sort -V | tail -n 1 || true)
    if [[ -n "$apksigner" && -x "$apksigner" ]]; then
        key_alias="${MYGO_ANDROID_KEY_ALIAS:-mypeless}"
        key_pass="${MYGO_ANDROID_KEY_PASSWORD:-$MYGO_ANDROID_KEYSTORE_PASSWORD}"
        "$apksigner" sign \
            --ks "$MYGO_ANDROID_KEYSTORE_PATH" \
            --ks-key-alias "$key_alias" \
            --ks-pass "pass:${MYGO_ANDROID_KEYSTORE_PASSWORD}" \
            --key-pass "pass:${key_pass}" \
            "$apk"
        "$apksigner" verify --print-certs "$apk"
    fi
fi

ls -lh "$apk" "$aab" 2>/dev/null || ls -lh "$apk"

if [[ "$install_after" == "1" ]]; then
    adb install -r "$apk"
fi
