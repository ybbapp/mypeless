#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")/.."
export CGO_ENABLED=0

version=$(plutil -extract version raw mygo.json)
arch=$(go env GOHOSTARCH)
if [[ -n "${CODESIGN_IDENTITY:-}" ]]; then
    go tool mygo build -sign "$CODESIGN_IDENTITY"
else
    go tool mygo build
fi

package_dir="build/darwin-${arch}"
app="$package_dir/Mypeless.app"
dmg="$package_dir/mypeless-${version}-${arch}.dmg"
plist="$app/Contents/Info.plist"
executable="$app/Contents/MacOS/$(plutil -extract CFBundleExecutable raw "$plist")"

codesign --verify --deep --strict --verbose=2 "$app"
if ! codesign -d --entitlements - --xml "$app" 2>/dev/null | grep -q "com.apple.security.device.audio-input"; then
    printf 'Missing com.apple.security.device.audio-input entitlement on %s\n' "$app" >&2
    exit 1
fi
hdiutil verify "$dmg"

for key in CFBundleShortVersionString CFBundleVersion; do
    actual=$(plutil -extract "$key" raw "$plist")
    if [[ "$actual" != "$version" ]]; then
        printf '%s is %s, expected %s\n' "$key" "$actual" "$version" >&2
        exit 1
    fi
    printf '%s = %s\n' "$key" "$actual"
done
for key in NSMicrophoneUsageDescription NSSpeechRecognitionUsageDescription; do
    description=$(plutil -extract "$key" raw "$plist")
    if [[ -z "$description" ]]; then
        printf '%s is empty\n' "$key" >&2
        exit 1
    fi
    printf '%s = %s\n' "$key" "$description"
done

go version -m "$executable" | awk '
    $1 == "build" && $2 == "CGO_ENABLED=0" { found = 1; print }
    END { if (!found) { print "Expected a CGO_ENABLED=0 binary" > "/dev/stderr"; exit 1 } }
'
otool -L "$executable" | awk '
    { print }
    NR > 1 && $1 !~ /^\/(usr\/lib\/|System\/Library\/)/ { unexpected = 1 }
    END { if (unexpected) { print "Unexpected non-system dynamic library" > "/dev/stderr"; exit 1 } }
'

app_bytes=$(find "$app" -type f -exec stat -f '%z' {} + | awk '{ total += $1 } END { printf "%.0f", total }')
printf '%s: %s bytes\n' "$app" "$app_bytes"
stat -f '%N: %z bytes' "$dmg" "$executable"
