load_helper_signing_config() {
    local config key value
    for config in "$root/.codesign.local" "${XDG_CONFIG_HOME:-$HOME/.config}/mypeless/codesign.env"; do
        [[ -f "$config" ]] || continue
        for key in CODESIGN_IDENTITY NOTARY_PROFILE RELEASE_SIGN NOTARIZE; do
            [[ -z "${!key:-}" ]] || continue
            value=$(awk -v key="$key" '
                {
                    sub(/^[[:space:]]*(export[[:space:]]+)?/, "")
                    if (index($0, key "=") == 1) {
                        value = substr($0, length(key) + 2)
                        gsub(/^[[:space:]]*["'\'']?|["'\'']?[[:space:]]*$/, "", value)
                        print value
                        exit
                    }
                }
            ' "$config")
            [[ -z "$value" ]] || printf -v "$key" '%s' "$value"
        done
    done
    RELEASE_SIGN=${RELEASE_SIGN:-0}
    NOTARIZE=${NOTARIZE:-0}
    case "$RELEASE_SIGN:$NOTARIZE" in
        [01]:[01]) ;;
        *) echo 'RELEASE_SIGN and NOTARIZE must be 0 or 1' >&2; return 1 ;;
    esac
}

resolve_helper_signing_identity() {
    security find-identity -v -p codesigning | awk -v identity="${CODESIGN_IDENTITY:-}" -v release="$1" '
        length($2) == 40 && $2 !~ /[^[:xdigit:]]/ {
            name = $0
            sub(/^[^"]*"/, "", name)
            sub(/".*$/, "", name)
            if (identity != "" && identity != name && tolower(identity) != tolower($2)) next
            if (name ~ /^Developer ID Application:/ && developer == "") developer = $2
            if (name ~ /^Apple Development:/ && development == "") development = $2
        }
        END {
            if (developer != "") print developer
            else if (release == 0 && development != "") print development
            else exit 1
        }
    '
}

verify_helper_signature() {
    local binary="$1" details
    shift
    codesign --verify --strict "$@" "$binary" || return
    details=$(codesign --display --verbose=4 "$binary" 2>&1) || return
    if [[ "$details" == *Signature=adhoc* ]]; then
        echo 'Refusing an ad-hoc signed helper' >&2
        return 1
    fi
}

helper_developer_requirement='anchor apple generic and certificate leaf[field.1.2.840.113635.100.6.1.13] exists'
