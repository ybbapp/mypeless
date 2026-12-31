#!/bin/bash
set -euo pipefail

# Publish decoupled IME lexicon packs to GitHub Releases without rebuilding or
# bumping desktop/mobile app binaries.
#
# Safety invariants:
#   1. Validates all required base packs (exact 3-entry packs[] for v0.3.215-v0.3.220
#      backward compatibility) and optional packs (e.g. lm-zh.pack in optional_packs[])
#      against ime-base-manifest.json (magic, exact byte size, exact SHA-256) BEFORE
#      any network or GitHub mutation.
#   2. NEVER marks the lexicon-only release tag as GitHub --latest (that would break
#      app auto-updaters fetching releases/latest/download/update-*.json).
#   3. Prevents torn manifests by ALWAYS uploading binary .pack files FIRST and
#      ime-base-manifest.json LAST (with --clobber).

usage() {
    cat <<'EOF'
Usage: scripts/publish-ime-packs.sh [options]

Publish IME dictionary packs independently of desktop/mobile app releases.

Options:
  --dist <dir>          Full IME pack dist directory containing ime-base-manifest.json
                        (default: $IME_FULL_DIST or ~/Library/Caches/mypeless/ime/v2)
  --repo <owner/repo>   GitHub repository (default: $IME_RELEASE_REPO or ybbapp/mypeless)
  --tag <tag>           Dedicated non-latest release tag (default: $IME_PACKS_TAG or ime-packs-latest)
  --skip-latest-bridge  Skip mirroring packs onto the current GitHub --latest app release
  --dry-run             Validate dist and print planned gh commands without mutating GitHub
  -h, --help            Show this help message and exit
EOF
}

dist_dir="${IME_FULL_DIST:-$HOME/Library/Caches/mypeless/ime/v2}"
repo="${IME_RELEASE_REPO:-ybbapp/mypeless}"
tag="${IME_PACKS_TAG:-ime-packs-latest}"
skip_latest_bridge=0
dry_run=0

while (( $# > 0 )); do
    case "$1" in
        --dist)
            if (( $# < 2 )) || [[ -z "$2" ]]; then
                echo "Error: --dist requires a non-empty directory argument." >&2
                exit 2
            fi
            dist_dir="$2"
            shift 2
            ;;
        --dist=*)
            dist_dir="${1#*=}"
            if [[ -z "$dist_dir" ]]; then
                echo "Error: --dist requires a non-empty directory argument." >&2
                exit 2
            fi
            shift
            ;;
        --repo)
            if (( $# < 2 )) || [[ -z "$2" ]]; then
                echo "Error: --repo requires a non-empty <owner/repo> argument." >&2
                exit 2
            fi
            repo="$2"
            shift 2
            ;;
        --repo=*)
            repo="${1#*=}"
            if [[ -z "$repo" ]]; then
                echo "Error: --repo requires a non-empty <owner/repo> argument." >&2
                exit 2
            fi
            shift
            ;;
        --tag)
            if (( $# < 2 )) || [[ -z "$2" ]]; then
                echo "Error: --tag requires a non-empty release tag." >&2
                exit 2
            fi
            tag="$2"
            shift 2
            ;;
        --tag=*)
            tag="${1#*=}"
            if [[ -z "$tag" ]]; then
                echo "Error: --tag requires a non-empty release tag." >&2
                exit 2
            fi
            shift
            ;;
        --skip-latest-bridge)
            skip_latest_bridge=1
            shift
            ;;
        --dry-run)
            dry_run=1
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Error: unknown option: $1" >&2
            usage >&2
            exit 2
            ;;
    esac
done

if [[ ! "$repo" =~ ^([A-Za-z0-9._-]+/)?[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]]; then
    echo "Error: invalid --repo value '$repo' (expected [host/]owner/repo)." >&2
    exit 2
fi

tag_lower=$(printf '%s' "$tag" | tr '[:upper:]' '[:lower:]')
if [[ -z "$tag" || "$tag" =~ [[:space:]] || "$tag_lower" == "latest" ]]; then
    echo "Error: invalid --tag value '$tag' (must be non-empty, no whitespace, and never 'latest')." >&2
    exit 2
fi

if ! command -v python3 >/dev/null 2>&1; then
    echo "Error: python3 is required to verify IME pack manifests and SHA-256 digests." >&2
    exit 1
fi

if (( dry_run == 0 )) && ! command -v gh >/dev/null 2>&1; then
    echo "Error: gh CLI is required for GitHub Releases publishing." >&2
    exit 1
fi

if [[ ! -d "$dist_dir" ]]; then
    echo "Error: IME dist directory does not exist: $dist_dir" >&2
    exit 1
fi

manifest_file="$dist_dir/ime-base-manifest.json"
if [[ ! -f "$manifest_file" ]]; then
    echo "Error: missing IME base manifest: $manifest_file. Run 'make ime-build-all' first." >&2
    exit 1
fi

verify_output=$(python3 - "$dist_dir" <<'PY'
import hashlib
import json
import pathlib
import sys

dist = pathlib.Path(sys.argv[1])
manifest_path = dist / "ime-base-manifest.json"

if not manifest_path.is_file():
    sys.exit(f"Error: missing {manifest_path}")

raw_manifest = manifest_path.read_bytes()
if len(raw_manifest) > 64 * 1024:
    sys.exit(f"Error: {manifest_path} exceeds 64 KiB limit ({len(raw_manifest)} bytes)")

try:
    meta = json.loads(raw_manifest.decode("utf-8"))
except Exception as exc:
    sys.exit(f"Error: invalid JSON in {manifest_path}: {exc}")

if not isinstance(meta, dict):
    sys.exit(f"Error: {manifest_path} root must be a JSON object")

version = meta.get("version")
if (
    meta.get("schema") != 1
    or meta.get("tier") != "full"
    or not isinstance(version, str)
    or not version
    or version.strip() != version
    or any(ch in version for ch in ("..", "/", "\\", "\x00"))
    or any(ord(ch) <= 0x20 or ord(ch) == 0x7F for ch in version)
):
    sys.exit(
        f"Error: invalid {manifest_path}: schema={meta.get('schema')!r}, "
        f"tier={meta.get('tier')!r}, version={version!r}"
    )

packs = meta.get("packs")
if not isinstance(packs, list):
    sys.exit(f"Error: invalid packs list in {manifest_path}")

required_specs = [
    ("base-zh", "base-zh.pack", "mpy1", b"MPY1", 96, 48 * 1024 * 1024),
    ("base-en", "base-en.pack", "mpy1", b"MPY1", 96, 16 * 1024 * 1024),
    ("assoc-zh", "assoc-zh.pack", "mpa1", b"MPA1", 64, 16 * 1024 * 1024),
]
optional_catalog = {
    "lm-zh": ("lm-zh.pack", "mlm1", b"MLM1", 64, 68 * 1024 * 1024),
}

if len(packs) != len(required_specs):
    sys.exit(
        f"Error: {manifest_path} packs[] must contain exactly {len(required_specs)} entries "
        f"(base-zh, base-en, assoc-zh) for v0.3.215-v0.3.220 compatibility, got {len(packs)}; "
        f"place optional packs such as lm-zh in optional_packs[]"
    )

def is_hex_sha256(val) -> bool:
    return isinstance(val, str) and len(val) == 64 and all(c in "0123456789abcdef" for c in val)

def verify_pack(spec: dict, pid: str, fname: str, fmt: str, magic: bytes, min_bytes: int, max_bytes: int):
    if spec.get("file") != fname or spec.get("format") != fmt:
        sys.exit(f"Error: {manifest_path} invalid entry for {pid}: {spec!r}")
    want_path = f"/api/compute/ime/packs/{fname}"
    if spec.get("path") not in (None, "", want_path):
        sys.exit(f"Error: {manifest_path} invalid path for {pid}: {spec.get('path')!r}")
    want_bytes = spec.get("bytes")
    if not isinstance(want_bytes, int) or isinstance(want_bytes, bool) or want_bytes < min_bytes or want_bytes > max_bytes:
        sys.exit(f"Error: {manifest_path} invalid bytes for {pid}: {want_bytes!r}")
    want_sha = spec.get("sha256")
    if not is_hex_sha256(want_sha):
        sys.exit(f"Error: {manifest_path} invalid sha256 for {pid}: {want_sha!r}")

    p = dist / fname
    if not p.is_file() or p.is_symlink():
        sys.exit(f"Error: missing or non-regular IME pack {p}")
    stat_size = p.stat().st_size
    if stat_size != want_bytes:
        sys.exit(f"Error: byte size mismatch for {p}: disk={stat_size}, manifest={want_bytes}")

    h = hashlib.sha256()
    header = bytearray()
    total_read = 0
    with p.open("rb") as fh:
        while True:
            chunk = fh.read(65536)
            if not chunk:
                break
            if len(header) < 4:
                need = 4 - len(header)
                header.extend(chunk[:need])
            total_read += len(chunk)
            h.update(chunk)

    if total_read != want_bytes:
        sys.exit(f"Error: read size mismatch for {p}: read={total_read}, manifest={want_bytes}")
    if bytes(header) != magic:
        sys.exit(f"Error: invalid magic for {p}: got {bytes(header)!r}, want {magic!r}")
    got_sha = h.hexdigest()
    if got_sha != want_sha:
        sys.exit(f"Error: SHA-256 mismatch for {p}: disk={got_sha}, manifest={want_sha}")
    return total_read, got_sha

by_id = {}
for item in packs:
    if not isinstance(item, dict) or not isinstance(item.get("id"), str):
        sys.exit(f"Error: malformed entry in packs[] of {manifest_path}: {item!r}")
    pid = item["id"]
    if pid in by_id:
        sys.exit(f"Error: duplicate pack id {pid!r} in {manifest_path}")
    by_id[pid] = item

verified_rows = []
for pid, fname, fmt, magic, min_b, max_b in required_specs:
    spec = by_id.get(pid)
    if spec is None:
        sys.exit(f"Error: {manifest_path} missing required pack id={pid}")
    size, sha = verify_pack(spec, pid, fname, fmt, magic, min_b, max_b)
    verified_rows.append(("required", pid, fname, size, sha))

optional_packs = meta.get("optional_packs")
seen_opt = set()
if optional_packs is not None:
    if not isinstance(optional_packs, list):
        sys.exit(f"Error: invalid optional_packs in {manifest_path} (expected array)")
    for item in optional_packs:
        if not isinstance(item, dict) or not isinstance(item.get("id"), str):
            sys.exit(f"Error: malformed entry in optional_packs[] of {manifest_path}: {item!r}")
        pid = item["id"]
        if pid in seen_opt:
            sys.exit(f"Error: duplicate optional pack id {pid!r} in {manifest_path}")
        if pid not in optional_catalog:
            sys.exit(f"Error: unsupported optional pack id {pid!r} in {manifest_path}")
        seen_opt.add(pid)
        fname, fmt, magic, min_b, max_b = optional_catalog[pid]
        size, sha = verify_pack(item, pid, fname, fmt, magic, min_b, max_b)
        verified_rows.append(("optional", pid, fname, size, sha))

if "lm-zh" not in seen_opt and (dist / "lm-zh.pack").exists():
    print(
        f"[ime] Note: {dist / 'lm-zh.pack'} exists on disk but is not listed in optional_packs; skipping upload.",
        file=sys.stderr,
    )

print(f"VERSION\t{version}")
for kind, pid, fname, size, sha in verified_rows:
    print(f"PACK\t{kind}\t{pid}\t{fname}\t{size}\t{sha}")
PY
)

manifest_version=""
binary_assets=()
pack_summary_lines=()

while IFS=$'\t' read -r rec_type col1 col2 col3 col4 col5; do
    case "$rec_type" in
        VERSION)
            manifest_version="$col1"
            ;;
        PACK)
            binary_assets+=("$dist_dir/$col3")
            pack_summary_lines+=("- \`$col3\` ($col1, $col2): $col4 bytes, sha256 \`$col5\`")
            ;;
    esac
done <<< "$verify_output"

if [[ -z "$manifest_version" || ${#binary_assets[@]} -lt 3 ]]; then
    echo "Error: internal verification error — failed to parse verified IME pack list." >&2
    exit 1
fi

echo "[ime] Verified full lexicon bundle in $dist_dir (version=$manifest_version, packs=${#binary_assets[@]}):"
for line in "${pack_summary_lines[@]}"; do
    echo "  $line"
done

format_cmd() {
    local out="" arg
    for arg in "$@"; do
        if [[ -n "$out" ]]; then
            out+=" "
        fi
        out+=$(printf '%q' "$arg")
    done
    printf '%s\n' "$out"
}

notes_file=""
cleanup() {
    if [[ -n "$notes_file" && -f "$notes_file" ]]; then
        rm -f "$notes_file"
    fi
}
trap cleanup EXIT INT TERM

notes_file=$(mktemp "${TMPDIR:-/tmp}/mypeless-ime-packs-notes.XXXXXX")
{
    printf '### Mypeless IME Lexicon Packs (`%s`)\n\n' "$manifest_version"
    printf 'Decoupled dictionary pack release (`--latest=false`; does not affect desktop/mobile app updaters).\n\n'
    printf 'Published at: `%s`\n\n' "$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
    for line in "${pack_summary_lines[@]}"; do
        printf '%s\n' "$line"
    done
} > "$notes_file"

release_title="Mypeless IME Lexicon Packs (${manifest_version})"

if (( dry_run == 1 )); then
    echo "[dry-run] Target repo: $repo"
    echo "[dry-run] Dedicated non-latest tag: $tag (--latest=false --prerelease=false)"
    echo "[dry-run] Step 1: Ensure non-latest release tag exists:"
    echo "  if ! $(format_cmd gh release view "$tag" --repo "$repo"); then"
    echo "    $(format_cmd gh release create "$tag" "${binary_assets[@]}" --repo "$repo" --title "$release_title" --notes-file "<notes>" --draft --latest=false --prerelease=false)"
    echo "    $(format_cmd gh release upload "$tag" "$manifest_file" --repo "$repo" --clobber)"
    echo "    $(format_cmd gh release edit "$tag" --repo "$repo" --draft=false --latest=false --prerelease=false)"
    echo "  else"
    echo "[dry-run] Step 2: Upload binary .pack files FIRST (--clobber):"
    echo "    $(format_cmd gh release upload "$tag" "${binary_assets[@]}" --repo "$repo" --clobber)"
    echo "[dry-run] Step 3: Upload ime-base-manifest.json LAST (--clobber):"
    echo "    $(format_cmd gh release upload "$tag" "$manifest_file" --repo "$repo" --clobber)"
    echo "    $(format_cmd gh release edit "$tag" --repo "$repo" --title "$release_title" --notes-file "<notes>" --latest=false --prerelease=false)"
    echo "  fi"
    if (( skip_latest_bridge == 0 )); then
        echo "[dry-run] Step 4: Mirror onto current GitHub --latest app release (binaries FIRST, manifest LAST; never alters --latest or update-*.json):"
        echo "  latest_tag=\$($(format_cmd gh release view --repo "$repo" --json tagName -q .tagName))"
        echo "  $(format_cmd gh release upload "<latest-app-release-tag>" "${binary_assets[@]}" --repo "$repo" --clobber)"
        echo "  $(format_cmd gh release upload "<latest-app-release-tag>" "$manifest_file" --repo "$repo" --clobber)"
    else
        echo "[dry-run] Step 4: Skipped (--skip-latest-bridge)."
    fi
    exit 0
fi

# Step 1-3: Publish to dedicated rolling non-latest release tag (binaries first, manifest last).
if gh release view "$tag" --repo "$repo" >/dev/null 2>&1; then
    echo "[publish] Updating non-latest release $tag on $repo (binaries FIRST, manifest LAST)..."
    gh release upload "$tag" "${binary_assets[@]}" --repo "$repo" --clobber
    gh release upload "$tag" "$manifest_file" --repo "$repo" --clobber
    gh release edit "$tag" \
        --repo "$repo" \
        --title "$release_title" \
        --notes-file "$notes_file" \
        --latest=false \
        --prerelease=false
else
    echo "[publish] Creating non-latest release $tag on $repo (binaries FIRST, manifest LAST)..."
    gh release create "$tag" "${binary_assets[@]}" \
        --repo "$repo" \
        --title "$release_title" \
        --notes-file "$notes_file" \
        --draft \
        --latest=false \
        --prerelease=false
    gh release upload "$tag" "$manifest_file" --repo "$repo" --clobber
    gh release edit "$tag" \
        --repo "$repo" \
        --draft=false \
        --latest=false \
        --prerelease=false
fi

# Step 4: Bridge upload onto current GitHub --latest app release so v0.3.215-v0.3.220
# clients fetching releases/latest/download/ also receive updated packs cleanly.
if (( skip_latest_bridge == 0 )); then
    latest_tag=$(gh release view --repo "$repo" --json tagName -q .tagName)
    if [[ -z "$latest_tag" ]]; then
        echo "Error: failed to resolve current GitHub --latest release tag on $repo." >&2
        exit 1
    fi
    if [[ "$latest_tag" == "$tag" ]]; then
        echo "Warning: current GitHub --latest release tag ($latest_tag) matches --tag ($tag); skipping duplicate bridge upload." >&2
    else
        echo "[publish] Mirroring lexicon packs onto current --latest app release $latest_tag (binaries FIRST, manifest LAST)..."
        gh release upload "$latest_tag" "${binary_assets[@]}" --repo "$repo" --clobber
        gh release upload "$latest_tag" "$manifest_file" --repo "$repo" --clobber
    fi
else
    echo "[publish] Skipping --latest app release bridge (--skip-latest-bridge)."
fi

echo "[publish] Published IME lexicon packs ($manifest_version) to $tag on $repo."
