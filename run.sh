#!/bin/sh
# qwork portable launcher — Linux / macOS
#
# Purpose: put ./bin first on PATH so qwork and its shell tool
# prefer the tools carried with the directory (e.g. ./bin/python),
# so the whole thing runs as-is on machines without a dev environment.
#
# Also: on first launch, auto-download standalone python3 into ./bin/python-dist,
# with pip bundled; pip install stays inside the directory, system python3 untouched.
# If it already exists, use it as-is - no repeat downloads.
#
# Constitution: docs/constitution.md Articles 1, 2, 5
#   - the whole directory is portable; data follows cwd, not the binary
#   - this script only fixes PATH + launches, it never changes the working directory
#   - downloading is an explicit exception: writes only to <workdir>/bin, never
#     system paths; QWORK_NO_PYTHON=1 disables auto-download,
#     QWORK_PYTHON_URL points at an internal mirror
#
# Usage:
#   ./run.sh "hello qwork"
#   ./run.sh -provider ollama -model llama3.1 "hi"
#   ./run.sh --version
#   ./run.sh update           Install the latest official qwork (no Python needed).
#   ./run.sh serve             Serve the web UI (auto-opens the browser;
#                               QWORK_NO_BROWSER=1 disables the pop-up).
#
# Layout assumption:
#   <workdir>/
#     run.sh            <- this file
#     run.bat           <- Windows version
#     bin/qwork         <- main binary
#     bin/python-dist/  <- auto-downloaded standalone python (bundled pip, optional)
#     bin/python, bin/python3, bin/pip  <- or drop your own in; existing ones win
#     qwork.toml        <- config, travels with the directory
#     .qwork/           <- runtime output
#
# Environment variables:
#   QWORK_NO_PYTHON=1        disable auto-download (use system python / for CI)
#   QWORK_NO_BROWSER=1       serve without auto-opening the browser
#   QWORK_PYTHON_VERSION=3.12.16   which cpython (default 3.12.16)
#   QWORK_PYTHON_RELEASE=20261208  python-build-standalone release tag
#   QWORK_PYTHON_URL=https://...   full tarball URL overriding the default (internal mirror)
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN_DIR="$SCRIPT_DIR/bin"
PYDIST="$BIN_DIR/python-dist"
PYBIN="$PYDIST/bin/python3"

# Maintenance never downloads Python or opens the workdir.
if [ "${1:-}" = update ]; then
  exec "$BIN_DIR/qwork" "$@"
fi

QWORK_PYTHON_VERSION="${QWORK_PYTHON_VERSION:-3.12.16}"
QWORK_PYTHON_RELEASE="${QWORK_PYTHON_RELEASE:-20261208}"

mkdir -p "$BIN_DIR"

# The key to keeping system python untouched: never read ~/.local packages.
PYTHONNOUSERSITE=1
export PYTHONNOUSERSITE
PIP_DISABLE_PIP_VERSION_CHECK=1
export PIP_DISABLE_PIP_VERSION_CHECK

# Force Python UTF-8 mode so CJK prints correctly even in C/POSIX locale.
PYTHONUTF8=1
export PYTHONUTF8
PYTHONIOENCODING=utf-8
export PYTHONIOENCODING

qwork_python_triple() {
  os="$(uname -s)"
  arch="$(uname -m)"
  case "$os" in
    Darwin)
      case "$arch" in
        arm64|aarch64) echo "aarch64-apple-darwin" ;;
        x86_64|amd64) echo "x86_64-apple-darwin" ;;
        *) echo "[qwork] unsupported macOS arch: $arch (override with QWORK_PYTHON_URL)" >&2; return 1 ;;
      esac
      ;;
    Linux)
      # musl (Alpine / OpenWrt etc.) needs the musl build; the gnu build won't run.
      libc="gnu"
      if [ -f /etc/alpine-release ]; then
        libc="musl"
      elif command -v ldd >/dev/null 2>&1 && ldd --version 2>&1 | grep -qi musl; then
        libc="musl"
      fi
      case "$arch" in
        x86_64|amd64) echo "x86_64-unknown-linux-$libc" ;;
        aarch64|arm64) echo "aarch64-unknown-linux-$libc" ;;
        *) echo "[qwork] unsupported Linux arch: $arch (override with QWORK_PYTHON_URL)" >&2; return 1 ;;
      esac
      ;;
    *)
      echo "[qwork] unsupported OS: $os (override with QWORK_PYTHON_URL)" >&2
      return 1
      ;;
  esac
}

qwork_python_url() {
  if [ -n "${QWORK_PYTHON_URL:-}" ]; then
    printf '%s\n' "$QWORK_PYTHON_URL"
    return 0
  fi
  triple="$(qwork_python_triple)" || return 1
  printf 'https://github.com/astral-sh/python-build-standalone/releases/download/%s/cpython-%s+%s-%s-install_only.tar.gz\n' \
    "$QWORK_PYTHON_RELEASE" "$QWORK_PYTHON_VERSION" "$QWORK_PYTHON_RELEASE" "$triple"
}

qwork_ensure_python() {
  # 1) Already available, skip the download.
  if [ -x "$PYBIN" ]; then
    return 0
  fi
  # 2) A python you dropped into ./bin yourself (legacy) counts too; never overwritten.
  if [ -x "$BIN_DIR/python3" ] || [ -x "$BIN_DIR/python" ]; then
    return 0
  fi
  # 3) Explicitly told not to - don't.
  if [ "${QWORK_NO_PYTHON:-0}" = "1" ]; then
    return 0
  fi

  url="$(qwork_python_url)" || return 1
  echo "[qwork] portable python not found, downloading to $PYDIST ..." >&2
  echo "[qwork]   $url" >&2

  tmp_tgz="${TMPDIR:-/tmp}/qwork-python-$$.tgz"
  tmp_dir="${TMPDIR:-/tmp}/qwork-python-$$-ex"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp_tgz' '$tmp_dir'" EXIT INT TERM
  mkdir -p "$tmp_dir"

  if command -v curl >/dev/null 2>&1; then
    curl -fsSL -o "$tmp_tgz" "$url" || {
      echo "[qwork] download failed: $url" >&2
      echo "[qwork] offline? pre-place python at $BIN_DIR/python3, or set QWORK_NO_PYTHON=1 / QWORK_PYTHON_URL=<mirror>" >&2
      return 1
    }
  elif command -v wget >/dev/null 2>&1; then
    wget -O "$tmp_tgz" "$url" || {
      echo "[qwork] download failed: $url" >&2
      return 1
    }
  else
    echo "[qwork] need curl or wget to fetch portable python (or pre-place $BIN_DIR/python3, or QWORK_NO_PYTHON=1)" >&2
    return 1
  fi

  mkdir -p "$PYDIST"
  # Tarball layout is python/...; strip one level straight into python-dist.
  tar -xzf "$tmp_tgz" -C "$PYDIST" --strip-components=1 || {
    echo "[qwork] extract failed: $tmp_tgz" >&2
    return 1
  }
  printf '%s\n' "$QWORK_PYTHON_VERSION+$QWORK_PYTHON_RELEASE" > "$PYDIST/.qwork-python-version"

  rm -rf "$tmp_tgz" "$tmp_dir"
  trap - EXIT INT TERM

  if [ ! -x "$PYBIN" ]; then
    echo "[qwork] portable python install broken: $PYBIN not executable" >&2
    return 1
  fi
  "$PYBIN" --version >&2
  "$PYBIN" -m pip --version >&2
  echo "[qwork] portable python ready: $PYBIN (pip installs stay inside $PYDIST, system python untouched)" >&2
}

qwork_ensure_python

# Already on PATH, don't add it twice.
case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) PATH="$BIN_DIR:$PATH"; export PATH ;;
esac
if [ -d "$PYDIST/bin" ]; then
  case ":$PATH:" in
    *":$PYDIST/bin:"*) ;;
    *) PATH="$PYDIST/bin:$PATH"; export PATH ;;
  esac
fi

# If the main binary is missing, say so plainly.
if [ ! -x "$BIN_DIR/qwork" ]; then
  echo "[qwork] missing $BIN_DIR/qwork (did you build? try: go build -o ./bin/qwork ./cmd/qwork)" >&2
  exit 1
fi

exec "$BIN_DIR/qwork" "$@"
