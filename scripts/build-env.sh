#!/usr/bin/env bash
# Shared build environment helper sourced by desktop and mobile packaging scripts.
# Compatible with macOS Bash 3.2.

BUILD_MODE="${BUILD_MODE:-debug}"
case "$BUILD_MODE" in
    debug|release) ;;
    *)
        echo "Error: invalid BUILD_MODE=$BUILD_MODE (expected debug or release)" >&2
        return 2 2>/dev/null || exit 2
        ;;
esac

BUILD_TIME_FORMAT="${BUILD_TIME_FORMAT:-%y%m%d-%H%M}"
if [[ -z "${BUILD_TIME:-}" && "$BUILD_MODE" == "debug" ]]; then
    BUILD_TIME="$(date "+${BUILD_TIME_FORMAT}")"
fi
BUILD_TIME="${BUILD_TIME:-}"

if [[ -z "${GIT_COMMIT:-}" ]]; then
    if [[ -n "${MYPELESS_GIT_COMMIT:-}" ]]; then
        GIT_COMMIT="$MYPELESS_GIT_COMMIT"
    else
        GIT_COMMIT="$(git rev-parse --short HEAD 2>/dev/null || true)"
    fi
fi

_mypeless_bi_version="${1:-${version:-}}"
if [[ -z "$_mypeless_bi_version" && -f mygo.json ]]; then
    _mypeless_bi_version="$(awk -F'"' '/"version"[[:space:]]*:/ { print $4; exit }' mygo.json)"
fi

export BUILD_MODE BUILD_TIME_FORMAT BUILD_TIME GIT_COMMIT
export MYPELESS_BUILD_MODE="$BUILD_MODE"
export MYPELESS_BUILD_TIME="$BUILD_TIME"
export MYPELESS_GIT_COMMIT="$GIT_COMMIT"

_mypeless_bi_pkg="github.com/ybbapp/mypeless/internal/buildinfo"
_mypeless_bi_quote() {
    local val="$1"
    if [[ "$val" == *[[:space:]]* ]]; then
        printf "'%s'" "$val"
    else
        printf '%s' "$val"
    fi
}

if [[ " ${MYGO_LDFLAGS:-} " != *" ${_mypeless_bi_pkg}.BuildMode="* ]]; then
    _mypeless_bi_flags="-X ${_mypeless_bi_pkg}.BuildMode=$(_mypeless_bi_quote "$BUILD_MODE")"
    if [[ -n "$BUILD_TIME" ]]; then
        _mypeless_bi_flags="${_mypeless_bi_flags} -X ${_mypeless_bi_pkg}.BuildTime=$(_mypeless_bi_quote "$BUILD_TIME")"
    fi
    if [[ -n "$_mypeless_bi_version" ]]; then
        _mypeless_bi_flags="${_mypeless_bi_flags} -X ${_mypeless_bi_pkg}.Version=$(_mypeless_bi_quote "$_mypeless_bi_version")"
    fi
    if [[ -n "$GIT_COMMIT" ]]; then
        _mypeless_bi_flags="${_mypeless_bi_flags} -X ${_mypeless_bi_pkg}.GitCommit=$(_mypeless_bi_quote "$GIT_COMMIT")"
    fi
    export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }${_mypeless_bi_flags}"
    unset _mypeless_bi_flags
fi

unset -f _mypeless_bi_quote
unset _mypeless_bi_pkg _mypeless_bi_version
