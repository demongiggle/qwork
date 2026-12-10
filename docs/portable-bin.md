# 可攜 ./bin 與啟動殼

> 位階：憲法（`constitution.md`）之下，實作細節。
> 憲法第 1、2 條說整包目錄帶著跑、資料跟著 `cwd` 走，
> 這份文件規定「跟著跑的工具」放哪裡、怎麼被找到。

## 概念

`qwork` 要呼叫外部工具（例如 `python`）時，不假設目標機器有開發環境。
做法是：整包目錄裡自帶一個 `./bin`，要用的工具丟進去，啟動時把它放到 `PATH` 最前面。

```text
<workdir>/                 你帶著跑的整包
  run.sh                  Linux / macOS 啟動殼
  run.bat                 Windows 啟動殼
  bin/
    qwork / qwork.exe     主程式
    python / python.exe   你帶的工具（可選，範例）
    ffmpeg / ...          其他你想帶的工具
  qwork.toml              設定，跟著目錄走
  .qwork/                 執行期產出
```

- `binary` 放哪都行，但可攜工具一律放 `<workdir>/bin`。
- 啟動殼只做兩件事：`PATH="<script dir>/bin:$PATH"` + 啟動主程式。
- 不 `cd`，工作目錄維持你的 `cwd`（憲法第 2 條）。

## 兩個啟動殼

| 平台 | 檔案 | 做法 |
|------|------|------|
| Linux / macOS | `run.sh` | `BIN_DIR="$(script dir)/bin"`，`PATH="$BIN_DIR:$PATH"`，`exec "$BIN_DIR/qwork" "$@"` |
| Windows (cmd) | `run.bat` | `BIN_DIR=%~dp0bin`，`PATH=%BIN_DIR%;%PATH%`，`"%BIN_DIR%\qwork.exe" %*` |

用法一樣，只是副檔名不同：

```sh
# Linux
./run.sh "hello qwork"
./run.sh --version

# Windows (cmd)
run.bat "hello qwork"
run.bat --version
```

參數原樣轉交給 `qwork`，所以 `-config / -provider / -model / -root` 都能用：

```sh
./run.sh -provider ollama -model llama3.1 "hi"
```

## 為什麼這樣就能用到 ./bin/python

`qwork` 的 `shell` tool 是用 `os/exec` 直接起子程序，會繼承 `qwork` 進程的 `PATH`。
啟動殼先把 `./bin` 插到最前面，之後不管是你在 shell 裡打 `python`，
還是 agent 的 `shell` tool 去跑 `python script.py`，找到的都是 `./bin/python`。

```text
run.sh -> PATH=.../bin:... -> qwork -> shell tool -> python
                                              ^^^^^^^^ 優先命中 ./bin/python
```

驗證方式（Linux）：

```sh
# 放一個假 python 進去試 PATH 順序
echo -e '#!/bin/sh\necho portable-python' > bin/python
chmod +x bin/python
./run.sh -provider echo "x"          # qwork 本體能跑
PATH="./bin:$PATH" python -V         # 等同啟動殼做的事
python --version                      # 應看到 portable-python
```

Windows 同理，把 `python.exe` 丟進 `bin\`，`run.bat` 會讓它優先被找到。

## 帶 python 到沒環境的機器

1. 在有環境的機器準備好 `python`（官方 embeddable zip / `uv python` / conda-pack 都行）。
2. 解開後把 `python` / `python.exe` + 需要的 `lib/` 一起放進 `<workdir>/bin/`。
3. 整包 `<workdir>/` 用 zip / USB / 雲端硬碟帶走。
4. 到新機器不需要安裝 python，直接 `./run.sh` / `run.bat` 就能用。

注意：

- Linux 的 binary 有 glibc / musl 差異，盡量在同系列系統上打包。
- Windows 注意 64 / 32 位元、以及 `python*.dll` 要跟著一起放進 `bin/`。
- 太大的 runtime（幾百 MB）不要進 git，`.gitignore` 的 `/bin/` 已經擋掉，帶著跑用複製目錄就好，不是用 `git push` 帶。

## 跟 git 的關係

- `run.sh / run.bat / docs/ / Makefile` 要進 git（啟動邏輯 + 發行邏輯是程式的一部分）。
- `/bin/` 不進 git（裡面是 build 產物 + 可攜 runtime，太大且跟平台綁定）。
- `/dist/` 不進 git（發行包，`make dist / make zip` 生出來，靠複製目錄或 `.zip` 帶走）。
- 分發可攜包 = `make dist && make zip`，不要 `git archive` 手工湊。詳見 `docs/dist.md`。

## 常見問題

- **直接打 `./bin/qwork` 行不行？** 行，但那樣不會補 `PATH`，會用到系統的 `python`。要可攜效果一律走 `run.sh / run.bat`。
- **啟動殼會改我的系統 PATH 嗎？** 不會，只改它自己跟它生出來的子程序，關掉就沒了。
- **PowerShell 呢？** 先用 `run.bat`，cmd 跟 PowerShell 都能叫 `.bat`。之後需要再補 `run.ps1`。
- **`bin/qwork` 不見了？** 啟動殼會明確報錯，不會靜靜 fallback 到別的版本。
