#!/bin/sh
# qwork portable launcher — Linux / macOS
#
# 目的：把 ./bin 放到 PATH 最前面，讓 qwork 及它的 shell tool
# 優先用到跟著目錄一起帶著跑的工具（例如 ./bin/python），
# 方便搬到沒有開發環境的機器上直接跑。
#
# 附帶：第一次啟動時自動下載 standalone python3 到 ./bin/python-dist，
# 自帶 pip，pip install 只寫進目錄裡，不碰系統 python3。
# 已存在就直接用，不重複下載。
#
# 憲法對應：docs/constitution.md 第 1、2、5 條
#   - 整包目錄帶著跑，資料跟著 cwd 走，不跟著 binary 走
#   - 這個 script 只補 PATH + 啟動，不改變工作目錄
#   - 下載是明示例外：寫進 <workdir>/bin，不寫系統路徑；
#     QWORK_NO_PYTHON=1 可關掉自動下載，QWORK_PYTHON_URL 可指到內網鏡像
#
# 用法：
#   ./run.sh "hello qwork"
#   ./run.sh -provider ollama -model llama3.1 "hi"
#   ./run.sh --version
#
# 佈局假設：
#   <workdir>/
#     run.sh            <- 這個檔案
#     run.bat           <- Windows 版
#     bin/qwork         <- 主程式
#     bin/python-dist/  <- 自動下載的 standalone python（自帶 pip，可選）
#     bin/python, bin/python3, bin/pip  <- 你自己放的也行，有就優先用
#     qwork.toml        <- 設定，跟著目錄走
#     .qwork/           <- 執行期產出
#
# 環境變數：
#   QWORK_NO_PYTHON=1        關掉自動下載（用系統 python / CI 用）
#   QWORK_PYTHON_VERSION=3.12.16   要哪版 cpython（預設 3.12.16）
#   QWORK_PYTHON_RELEASE=20261208  對應 python-build-standalone 的 release tag
#   QWORK_PYTHON_URL=https://...   完整 tarball URL 蓋掉預設（內網鏡像用）
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN_DIR="$SCRIPT_DIR/bin"
PYDIST="$BIN_DIR/python-dist"
PYBIN="$PYDIST/bin/python3"

QWORK_PYTHON_VERSION="${QWORK_PYTHON_VERSION:-3.12.16}"
QWORK_PYTHON_RELEASE="${QWORK_PYTHON_RELEASE:-20261208}"

mkdir -p "$BIN_DIR"

# 系統 python 完全不受影響的關鍵：不要讀 ~/.local 的包。
PYTHONNOUSERSITE=1
export PYTHONNOUSERSITE
PIP_DISABLE_PIP_VERSION_CHECK=1
export PIP_DISABLE_PIP_VERSION_CHECK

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
      # musl（Alpine / OpenWrt 之類）要用 musl 版，不然 gnu 版跑不起來。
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
  # 1) 已經有就能用，直接跳過下載。
  if [ -x "$PYBIN" ]; then
    return 0
  fi
  # 2) 使用者自己丟進 ./bin 的 python（舊用法）也算數，不覆寫。
  if [ -x "$BIN_DIR/python3" ] || [ -x "$BIN_DIR/python" ]; then
    return 0
  fi
  # 3) 明確說不要就不要。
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
  # tarball 內層是 python/...，strip 掉一層直接進 python-dist。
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

# 已經在 PATH 裡就不要重複加。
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

# 主程式不存在給一句人話。
if [ ! -x "$BIN_DIR/qwork" ]; then
  echo "[qwork] missing $BIN_DIR/qwork (did you build? try: go build -o ./bin/qwork ./cmd/qwork)" >&2
  exit 1
fi

exec "$BIN_DIR/qwork" "$@"
