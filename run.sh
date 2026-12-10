#!/bin/sh
# qwork portable launcher — Linux / macOS
#
# 目的：把 ./bin 放到 PATH 最前面，讓 qwork 及它的 shell tool
# 優先用到跟著目錄一起帶著跑的工具（例如 ./bin/python），
# 方便搬到沒有開發環境的機器上直接跑。
#
# 憲法對應：docs/constitution.md 第 1、2 條
#   - 整包目錄帶著跑，資料跟著 cwd 走，不跟著 binary 走
#   - 這個 script 只負責補 PATH + 啟動，不改變工作目錄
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
#     bin/python        <- 你自己放的可攜工具（可選）
#     qwork.toml        <- 設定，跟著目錄走
#     .qwork/           <- 執行期產出
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN_DIR="$SCRIPT_DIR/bin"

# ./bin 不存在就直接報錯，不要靜靜用系統的 python 造成誤會。
if [ ! -d "$BIN_DIR" ]; then
  echo "[qwork] missing bin dir: $BIN_DIR" >&2
  exit 1
fi

# 已經在 PATH 裡就不要重複加。
case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) PATH="$BIN_DIR:$PATH"; export PATH ;;
esac

# 主程式不存在給一句人話。
if [ ! -x "$BIN_DIR/qwork" ]; then
  echo "[qwork] missing $BIN_DIR/qwork (did you build? try: go build -o ./bin/qwork ./cmd/qwork)" >&2
  exit 1
fi

exec "$BIN_DIR/qwork" "$@"
