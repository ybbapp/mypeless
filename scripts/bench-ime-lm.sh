#!/usr/bin/env bash
set -euo pipefail

# Native cross-platform IME 3-gram LM benchmark runner.
# Compiles and runs BOTH iOS Swift (swiftc -O) and Android Kotlin (JVM)
# real-pack decoders in parallel against base-zh.pack + lm-zh.pack, then
# prints side-by-side accuracy, cross-platform parity diff, and p50/p95 latency.

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
IOS_DIR="$REPO_ROOT/internal/mobileapp/ios"
ANDROID_DIR="$REPO_ROOT/internal/mobileapp/android"

DIST_DIR="$HOME/Library/Application Support/Mypeless/ime/full"
WARMUP_ROUNDS=2
BENCH_ROUNDS=3
TARGET_P95_MS="1.5"
MAX_P95_MS="5.0"
MIN_PARITY_PCT="100.0"
VERBOSE=0

usage() {
    cat <<EOF
Usage: $(basename "$0") [options]

Options:
  --dist <dir>            Directory containing base-zh.pack & lm-zh.pack
                          (default: ~/Library/Application Support/Mypeless/ime/full)
  --warmup <N>            Warmup rounds over full corpus before timing (default: 2)
  --rounds <N>            Timed rounds over full corpus (default: 3)
  --max-p95-ms <ms>       Fail if either engine's base+lm keystroke p95 exceeds <ms>
                          (0 disables; default: 5.0; target budget shown at 1.5 ms)
  --strict                Enforce strict 1.5 ms p95 target (--max-p95-ms 1.5 --min-parity-pct 100.0)
  --min-parity-pct <pct>  Fail if Swift vs Kotlin parity falls below <pct> (0 disables; default: 100.0)
  --verbose               Print every sentence's Swift & Kotlin Top-1 outputs
  -h, --help              Show this help
EOF
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --dist)
            [[ $# -ge 2 ]] || { echo "Error: --dist requires a directory" >&2; exit 2; }
            DIST_DIR="$2"
            shift 2
            ;;
        --warmup)
            [[ $# -ge 2 ]] || { echo "Error: --warmup requires an integer" >&2; exit 2; }
            WARMUP_ROUNDS="$2"
            shift 2
            ;;
        --rounds)
            [[ $# -ge 2 ]] || { echo "Error: --rounds requires an integer" >&2; exit 2; }
            BENCH_ROUNDS="$2"
            shift 2
            ;;
        --max-p95-ms)
            [[ $# -ge 2 ]] || { echo "Error: --max-p95-ms requires a number" >&2; exit 2; }
            MAX_P95_MS="$2"
            shift 2
            ;;
        --strict)
            MAX_P95_MS="$TARGET_P95_MS"
            MIN_PARITY_PCT="100.0"
            shift
            ;;
        --min-parity-pct)
            [[ $# -ge 2 ]] || { echo "Error: --min-parity-pct requires a number" >&2; exit 2; }
            MIN_PARITY_PCT="$2"
            shift 2
            ;;
        --verbose)
            VERBOSE=1
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Error: unknown argument: $1" >&2
            usage >&2
            exit 2
            ;;
    esac
done

if [[ ! -f "$DIST_DIR/base-zh.pack" ]]; then
    echo "Error: base-zh.pack not found in $DIST_DIR" >&2
    exit 1
fi
if [[ ! -f "$DIST_DIR/lm-zh.pack" ]]; then
    echo "Error: lm-zh.pack not found in $DIST_DIR" >&2
    exit 1
fi

if ! command -v swiftc >/dev/null 2>&1; then
    echo "Error: swiftc not found in PATH" >&2
    exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
    echo "Error: python3 not found in PATH" >&2
    exit 1
fi

# Resolve JDK if java is not yet on PATH (mirrors scripts/build-android.sh).
if ! command -v java >/dev/null 2>&1; then
    for candidate in \
        "/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home" \
        "/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home" \
        "/opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home"; do
        if [[ -x "$candidate/bin/java" ]]; then
            export JAVA_HOME="$candidate"
            export PATH="$JAVA_HOME/bin:$PATH"
            break
        fi
    done
fi
if ! command -v java >/dev/null 2>&1; then
    echo "Error: java not found in PATH" >&2
    exit 1
fi

# Resolve Kotlin compiler: prefer `kotlinc` in PATH, else fall back to cached
# `kotlin-compiler-embeddable` jars in repo / main-worktree / user Gradle cache.
KOTLIN_MODE=""
KOTLIN_COMPILER_JAR=""
KOTLIN_STDLIB_JAR=""
KOTLIN_CP=""

find_gradle_jar() {
    local cache_root="$1"
    local group_path="$2"
    local artifact="$3"
    local dir="$cache_root/$group_path/$artifact"
    [[ -d "$dir" ]] || return 1
    local found
    found="$(find "$dir" -maxdepth 4 -type f -name "${artifact}-*.jar" ! -name "*-sources.jar" ! -name "*-javadoc.jar" 2>/dev/null | sort -V | tail -n 1 || true)"
    [[ -n "$found" ]] || return 1
    printf '%s\n' "$found"
}

if command -v kotlinc >/dev/null 2>&1; then
    KOTLIN_MODE="kotlinc"
else
    COMMON_GIT_DIR="$(git -C "$REPO_ROOT" rev-parse --git-common-dir 2>/dev/null || true)"
    MAIN_REPO_ROOT=""
    if [[ -n "$COMMON_GIT_DIR" ]]; then
        MAIN_REPO_ROOT="$(cd "$REPO_ROOT" && cd "$COMMON_GIT_DIR/.." 2>/dev/null && pwd || true)"
    fi
    GRADLE_CACHE_CANDIDATES=(
        "$REPO_ROOT/build/mypeless-gradle/caches/modules-2/files-2.1"
        "${MAIN_REPO_ROOT:+$MAIN_REPO_ROOT/build/mypeless-gradle/caches/modules-2/files-2.1}"
        "$HOME/.gradle/caches/modules-2/files-2.1"
    )
    for cache_root in "${GRADLE_CACHE_CANDIDATES[@]}"; do
        [[ -n "$cache_root" && -d "$cache_root" ]] || continue
        comp_jar="$(find_gradle_jar "$cache_root" "org.jetbrains.kotlin" "kotlin-compiler-embeddable" || true)"
        std_jar="$(find_gradle_jar "$cache_root" "org.jetbrains.kotlin" "kotlin-stdlib" || true)"
        if [[ -n "$comp_jar" && -n "$std_jar" ]]; then
            KOTLIN_MODE="embeddable"
            KOTLIN_COMPILER_JAR="$comp_jar"
            KOTLIN_STDLIB_JAR="$std_jar"
            KOTLIN_CP="$comp_jar:$std_jar"
            for extra in \
                "org.jetbrains.kotlin:kotlin-script-runtime" \
                "org.jetbrains.kotlin:kotlin-reflect" \
                "org.jetbrains.kotlin:kotlin-daemon-embeddable" \
                "org.jetbrains.kotlinx:kotlinx-coroutines-core-jvm" \
                "org.jetbrains:annotations"; do
                g="${extra%%:*}"
                a="${extra##*:}"
                j="$(find_gradle_jar "$cache_root" "$g" "$a" || true)"
                if [[ -n "$j" ]]; then
                    KOTLIN_CP="$KOTLIN_CP:$j"
                fi
            done
            break
        fi
    done
fi

if [[ -z "$KOTLIN_MODE" ]]; then
    echo "Error: neither 'kotlinc' nor Gradle cached kotlin-compiler-embeddable was found." >&2
    echo "Install kotlinc (e.g., 'brew install kotlin') or run a Gradle Android build once." >&2
    exit 1
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/mypeless-lm-bench.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT

SWIFT_BIN="$WORK_DIR/lm-bench-swift"
KOTLIN_OUT="$WORK_DIR/lm-bench-kotlin.jar"
SWIFT_BUILD_LOG="$WORK_DIR/swift-build.log"
KOTLIN_BUILD_LOG="$WORK_DIR/kotlin-build.log"
SWIFT_JSON="$WORK_DIR/swift-result.json"
KOTLIN_JSON="$WORK_DIR/kotlin-result.json"
SWIFT_RUN_LOG="$WORK_DIR/swift-run.log"
KOTLIN_RUN_LOG="$WORK_DIR/kotlin-run.log"

echo "==> Building Swift (-O -whole-module-optimization -warnings-as-errors) and Kotlin (-Werror, mode=$KOTLIN_MODE) in parallel..."

compile_swift() {
    swiftc -O -whole-module-optimization -swift-version 5 -warnings-as-errors \
        "$IOS_DIR/MPYFile.swift" \
        "$IOS_DIR/AssocPack.swift" \
        "$IOS_DIR/LanguageModelPack.swift" \
        "$IOS_DIR/MypelessKeyboard/PinyinPack.swift" \
        "$IOS_DIR/MypelessKeyboard/KeyboardLayoutSpec.swift" \
        "$IOS_DIR/MypelessKeyboard/PinyinDecoder.swift" \
        "$IOS_DIR/MypelessKeyboardTests/LMBenchmark.swift" \
        -o "$SWIFT_BIN"
}

compile_kotlin() {
    local sources=(
        "$ANDROID_DIR/PinyinPack.kt"
        "$ANDROID_DIR/AssocPack.kt"
        "$ANDROID_DIR/LanguageModelPack.kt"
        "$ANDROID_DIR/PinyinDecoder.kt"
        "$ANDROID_DIR/test/LMBenchmark.kt"
    )
    if [[ "$KOTLIN_MODE" == "kotlinc" ]]; then
        kotlinc -Werror -include-runtime "${sources[@]}" -d "$KOTLIN_OUT"
    else
        java -Xmx1g -cp "$KOTLIN_CP" org.jetbrains.kotlin.cli.jvm.K2JVMCompiler \
            -Werror -no-stdlib -classpath "$KOTLIN_STDLIB_JAR" \
            "${sources[@]}" -d "$KOTLIN_OUT"
    fi
}

compile_swift >"$SWIFT_BUILD_LOG" 2>&1 &
SWIFT_BUILD_PID=$!
compile_kotlin >"$KOTLIN_BUILD_LOG" 2>&1 &
KOTLIN_BUILD_PID=$!

BUILD_FAILED=0
if ! wait "$SWIFT_BUILD_PID"; then
    echo "FAIL: Swift compilation failed:" >&2
    cat "$SWIFT_BUILD_LOG" >&2
    BUILD_FAILED=1
fi
if ! wait "$KOTLIN_BUILD_PID"; then
    echo "FAIL: Kotlin compilation failed:" >&2
    cat "$KOTLIN_BUILD_LOG" >&2
    BUILD_FAILED=1
fi
if [[ "$BUILD_FAILED" -ne 0 ]]; then
    exit 1
fi
echo "    Build succeeded with 0 warnings/errors."

echo "==> Running Swift and Kotlin real-pack benchmarks in parallel against: $DIST_DIR"

COMMON_ARGS=(--dist "$DIST_DIR" --warmup "$WARMUP_ROUNDS" --rounds "$BENCH_ROUNDS")

"$SWIFT_BIN" "${COMMON_ARGS[@]}" --json "$SWIFT_JSON" >"$SWIFT_RUN_LOG" 2>&1 &
SWIFT_RUN_PID=$!

if [[ "$KOTLIN_MODE" == "kotlinc" ]]; then
    java -cp "$KOTLIN_OUT" dev.mygo.LMBenchmark "${COMMON_ARGS[@]}" --json "$KOTLIN_JSON" >"$KOTLIN_RUN_LOG" 2>&1 &
else
    java -cp "$KOTLIN_OUT:$KOTLIN_STDLIB_JAR" dev.mygo.LMBenchmark "${COMMON_ARGS[@]}" --json "$KOTLIN_JSON" >"$KOTLIN_RUN_LOG" 2>&1 &
fi
KOTLIN_RUN_PID=$!

RUN_FAILED=0
if ! wait "$SWIFT_RUN_PID"; then
    echo "FAIL: Swift benchmark run failed:" >&2
    cat "$SWIFT_RUN_LOG" >&2
    RUN_FAILED=1
fi
if ! wait "$KOTLIN_RUN_PID"; then
    echo "FAIL: Kotlin benchmark run failed:" >&2
    cat "$KOTLIN_RUN_LOG" >&2
    RUN_FAILED=1
fi
if [[ "$RUN_FAILED" -ne 0 ]]; then
    exit 1
fi

python3 - "$SWIFT_JSON" "$KOTLIN_JSON" "$TARGET_P95_MS" "$MAX_P95_MS" "$MIN_PARITY_PCT" "$VERBOSE" <<'PY'
import json
import sys

swift_path, kotlin_path, target_p95_str, max_p95_str, min_parity_str, verbose_str = sys.argv[1:7]
target_p95 = float(target_p95_str)
max_p95 = float(max_p95_str)
min_parity = float(min_parity_str)
verbose = verbose_str == "1"

with open(swift_path, "r", encoding="utf-8") as f:
    sw = json.load(f)
with open(kotlin_path, "r", encoding="utf-8") as f:
    kt = json.load(f)

corpus_sw = sw["corpus"]
corpus_kt = kt["corpus"]
if corpus_sw != corpus_kt:
    print("FAIL: Swift and Kotlin benchmark corpora are out of sync!", file=sys.stderr)
    sys.exit(1)

n = len(corpus_sw)
pi = sw["pack_info"]
print()
print("============================================================================================")
print("  Mypeless Native Cross-Platform IME LM Benchmark (Swift -O vs Kotlin JVM)")
print("============================================================================================")
print(f"  Pack dir : {sw['dist']}")
print(
    f"  Packs    : base-zh.pack ({pi['base_bytes'] / 1048576.0:.1f} MiB, {pi.get('base_words', 0):,} words) + "
    f"lm-zh.pack ({pi['lm_bytes'] / 1048576.0:.1f} MiB, "
    f"{pi['lm_unigrams']:,} uni / {pi['lm_bigrams']:,} bi / {pi['lm_trigrams']:,} tri)"
)
print(
    f"  Corpus   : {n} long Chinese sentences ({sw['base_only']['char_total']} chars), "
    f"warmup={sw['warmup_rounds']}, rounds={sw['bench_rounds']} "
    f"({sw['base_only']['inc_samples']} keystroke / {n * sw['bench_rounds']} cold samples per mode)"
)
print("----------------------------------------------------------------------------------------------------------------")
print(
    f"{'Engine & Mode':<25} | {'Top-1 Exact':>14} | {'Char Acc':>15} | "
    f"{'key p50':>7} | {'key p95':>7} | {'key max':>7} | {'cold p50':>8} | {'cold p95':>8}"
)
print("----------------------------------------------------------------------------------------------------------------")

def fmt_row(label, m):
    exact_str = f"{m['exact_hits']:2d}/{m['exact_total']:2d} ({m['exact_pct']:5.1f}%)"
    char_str = f"{m['char_hits']:3d}/{m['char_total']:3d} ({m['char_pct']:5.1f}%)"
    print(
        f"{label:<25} | {exact_str:>14} | {char_str:>15} | "
        f"{m['inc_p50_ms']:7.3f} | {m['inc_p95_ms']:7.3f} | {m['inc_max_ms']:7.3f} | "
        f"{m['cold_p50_ms']:8.3f} | {m['cold_p95_ms']:8.3f}"
    )

fmt_row("Swift  | base-zh only", sw["base_only"])
fmt_row("Swift  | base-zh + lm-zh", sw["base_plus_lm"])
fmt_row("Kotlin | base-zh only", kt["base_only"])
fmt_row("Kotlin | base-zh + lm-zh", kt["base_plus_lm"])
print("----------------------------------------------------------------------------------------------------------------")

sw_d_exact = sw["base_plus_lm"]["exact_pct"] - sw["base_only"]["exact_pct"]
sw_d_char = sw["base_plus_lm"]["char_pct"] - sw["base_only"]["char_pct"]
kt_d_exact = kt["base_plus_lm"]["exact_pct"] - kt["base_only"]["exact_pct"]
kt_d_char = kt["base_plus_lm"]["char_pct"] - kt["base_only"]["char_pct"]
print(
    f"  LM Lift  : Swift  Exact {sw_d_exact:+.1f} pp ({sw['base_plus_lm']['exact_hits'] - sw['base_only']['exact_hits']:+d} sent), "
    f"Char {sw_d_char:+.2f} pp"
)
print(
    f"             Kotlin Exact {kt_d_exact:+.1f} pp ({kt['base_plus_lm']['exact_hits'] - kt['base_only']['exact_hits']:+d} sent), "
    f"Char {kt_d_char:+.2f} pp"
)

print("\n  Category Breakdown (Swift / Kotlin base-zh -> base-zh + lm-zh):")
print(f"  {'Category':<12} | {'Swift Exact':>16} | {'Swift Char':>18} | {'Kotlin Exact':>16} | {'Kotlin Char':>18}")
print("  " + "-" * 90)
for sc, kc in zip(sw["by_category"], kt["by_category"]):
    s_bc = sc["base_char_hits"] * 100.0 / sc["char_total"]
    s_lc = sc["lm_char_hits"] * 100.0 / sc["char_total"]
    k_bc = kc["base_char_hits"] * 100.0 / kc["char_total"]
    k_lc = kc["lm_char_hits"] * 100.0 / kc["char_total"]
    print(
        f"  {sc['category']:<12} | "
        f"{sc['base_exact']:2d}/{sc['count']:2d} -> {sc['lm_exact']:2d}/{sc['count']:2d}     | "
        f"{s_bc:5.1f}% -> {s_lc:5.1f}%   | "
        f"{kc['base_exact']:2d}/{kc['count']:2d} -> {kc['lm_exact']:2d}/{kc['count']:2d}     | "
        f"{k_bc:5.1f}% -> {k_lc:5.1f}%"
    )

def parity_report(mode_key, title):
    s_outs = sw[mode_key]["outputs"]
    k_outs = kt[mode_key]["outputs"]
    matches = 0
    mismatches = []
    for idx, item in enumerate(corpus_sw):
        if s_outs[idx] == k_outs[idx]:
            matches += 1
        else:
            mismatches.append((item, s_outs[idx], k_outs[idx]))
    pct = matches * 100.0 / n
    print(f"\n  Parity ({title}): {matches}/{n} ({pct:.2f}%)")
    for item, s_out, k_out in mismatches:
        print(
            f"    MISMATCH #{item['id']:02d} [{item['category']}] {item['pinyin']}\n"
            f"      expected: {item['expected']}\n"
            f"      swift   : {s_out}\n"
            f"      kotlin  : {k_out}"
        )
    return pct, mismatches

base_parity_pct, _ = parity_report("base_only", "base-zh only")
lm_parity_pct, lm_mismatches = parity_report("base_plus_lm", "base-zh + lm-zh.pack")

# Highlight LM improvements and regressions (on Swift, which mirrors Kotlin when parity=100%)
improved = []
regressed = []
still_wrong = []
for idx, item in enumerate(corpus_sw):
    b_out = sw["base_only"]["outputs"][idx]
    l_out = sw["base_plus_lm"]["outputs"][idx]
    b_ok = b_out == item["expected"]
    l_ok = l_out == item["expected"]
    if not b_ok and l_ok:
        improved.append((item, b_out, l_out))
    elif b_ok and not l_ok:
        regressed.append((item, b_out, l_out))
    elif not b_ok and not l_ok:
        still_wrong.append((item, b_out, l_out))

print(f"\n  LM Transitions (Swift): +{len(improved)} fixed, -{len(regressed)} regressed, {len(still_wrong)} remaining errors")
if improved:
    print("  Fixed by lm-zh.pack:")
    for item, b_out, l_out in improved:
        print(f"    +#{item['id']:02d} [{item['category']}] {item['pinyin']}: {b_out} -> {l_out}")
if regressed:
    print("  Regressed by lm-zh.pack:")
    for item, b_out, l_out in regressed:
        print(f"    -#{item['id']:02d} [{item['category']}] {item['pinyin']}: {b_out} -> {l_out} (exp: {item['expected']})")
if verbose or still_wrong:
    if verbose:
        print("\n  Full Per-Sentence Results:")
        for idx, item in enumerate(corpus_sw):
            sb = sw["base_only"]["outputs"][idx]
            sl = sw["base_plus_lm"]["outputs"][idx]
            kl = kt["base_plus_lm"]["outputs"][idx]
            mark = "OK" if sl == item["expected"] else "XX"
            par = "=" if sl == kl else "!"
            print(f"    #{item['id']:02d} [{item['category']:<9}] [{mark}][{par}] {item['pinyin']}")
            print(f"        exp={item['expected']} | base={sb} | sw_lm={sl} | kt_lm={kl}")
    else:
        print("  Remaining Top-1 misses with lm-zh.pack:")
        for item, b_out, l_out in still_wrong:
            print(f"    ~#{item['id']:02d} [{item['category']}] {item['pinyin']}: exp={item['expected']} | base={b_out} | lm={l_out}")

print(
    f"  Target   : keystroke p95 <= {target_p95:.2f} ms | "
    f"Swift base+lm = {sw['base_plus_lm']['inc_p95_ms']:.3f} ms "
    f"({'MEETS TARGET' if sw['base_plus_lm']['inc_p95_ms'] <= target_p95 else 'ABOVE TARGET'}), "
    f"Kotlin base+lm = {kt['base_plus_lm']['inc_p95_ms']:.3f} ms "
    f"({'MEETS TARGET' if kt['base_plus_lm']['inc_p95_ms'] <= target_p95 else 'ABOVE TARGET'})"
)
print("============================================================================================")

failures = []
if max_p95 > 0.0:
    if sw["base_plus_lm"]["inc_p95_ms"] > max_p95:
        failures.append(f"Swift base+lm keystroke p95 {sw['base_plus_lm']['inc_p95_ms']:.3f} ms > gate {max_p95:.3f} ms")
    if kt["base_plus_lm"]["inc_p95_ms"] > max_p95:
        failures.append(f"Kotlin base+lm keystroke p95 {kt['base_plus_lm']['inc_p95_ms']:.3f} ms > gate {max_p95:.3f} ms")

if sw["base_plus_lm"]["exact_hits"] < sw["base_only"]["exact_hits"]:
    failures.append(
        f"Swift LM regressed exact accuracy: {sw['base_plus_lm']['exact_hits']} < {sw['base_only']['exact_hits']}"
    )
if kt["base_plus_lm"]["exact_hits"] < kt["base_only"]["exact_hits"]:
    failures.append(
        f"Kotlin LM regressed exact accuracy: {kt['base_plus_lm']['exact_hits']} < {kt['base_only']['exact_hits']}"
    )

if min_parity > 0.0:
    if base_parity_pct + 1e-9 < min_parity:
        failures.append(f"base-zh only parity {base_parity_pct:.2f}% < {min_parity:.2f}%")
    if lm_parity_pct + 1e-9 < min_parity:
        failures.append(f"base-zh + lm-zh.pack parity {lm_parity_pct:.2f}% < {min_parity:.2f}%")

if failures:
    for msg in failures:
        print(f"FAIL: {msg}", file=sys.stderr)
    sys.exit(1)

gate_desc = f"{max_p95:.1f} ms" if max_p95 > 0.0 else "disabled"
print(
    f"PASS: Parity={lm_parity_pct:.2f}% ({n - len(lm_mismatches)}/{n}), "
    f"LM lift={sw_d_exact:+.1f} pp Exact / {sw_d_char:+.2f} pp Char, "
    f"latency within gate ({gate_desc})."
)
PY
