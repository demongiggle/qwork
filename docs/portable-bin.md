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
    python-dist/          自動下載的 standalone python（自帶 pip）
      bin/python3         Linux/macOS 本體
      python.exe          Windows 本體
    python / python3      你自己放的也行（舊用法，有就優先用，不覆寫）
    ffmpeg / ...          其他你想帶的工具
  qwork.toml              設定，跟著目錄走
  .qwork/                 執行期產出
```

- `binary` 放哪都行，但可攜工具一律放 `<workdir>/bin`。
- 啟動殼只做三件事：`確保 python 在` + `PATH="<script dir>/bin:..."` + 啟動主程式。
- 不 `cd`，工作目錄維持你的 `cwd`（憲法第 2 條）。

## 兩個啟動殼

| 平台 | 檔案 | 做法 |
|------|------|------|
| Linux / macOS | `run.sh` | `BIN_DIR="$(script dir)/bin"`，`PATH="$BIN_DIR:$PYDIST/bin:$PATH"`，`exec "$BIN_DIR/qwork" "$@"` |
| Windows (cmd) | `run.bat` | `BIN_DIR=%~dp0bin`，`PATH=%BIN_DIR%;%PYDIR%;%PYDIR%\Scripts;%PATH%`，`"%BIN_DIR%\qwork.exe" %*` |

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

## 自動下載 standalone python3

第一次啟動時，如果 `./bin` 裡還沒有 python，啟動殼會自動下載：

```text
來源：astral-sh/python-build-standalone（GitHub releases）
  Linux x86_64: cpython-3.12.16+20261208-x86_64-unknown-linux-gnu-install_only.tar.gz
  Windows x86_64: cpython-...-x86_64-pc-windows-msvc-install_only.tar.gz
  macOS / ARM64 / musl（Alpine）會按 uname 自動切 triple
版本：預設 3.12.16（QWORK_PYTHON_VERSION），release tag 20261208
位置：解到 ./bin/python-dist（tarball 內層 python/... strip 一層）
```

行為保證：

- `bin/python-dist/bin/python3`（Linux）/ `bin/python-dist/python.exe`（Windows）已存在 → **直接用，不下載**。
- 你以前手動丟進 `bin/python` / `bin/python3` / `bin/python.exe` 的 → **照樣認，不覆寫**。
- 第二次啟動 → 靜靜跳過，沒有下載訊息。
- 下載失敗（沒網路）→ 報錯並告訴你三條路：先放好 `bin/python3`、設 `QWORK_PYTHON_URL=<鏡像>`、或 `QWORK_NO_PYTHON=1` 跳過。

```sh
# 關掉自動下載（CI / 堅持用系統 python 時）
QWORK_NO_PYTHON=1 ./run.sh --version

# 換版本 / 換鏡像（內網、air-gapped 用）
QWORK_PYTHON_VERSION=3.12.16 QWORK_PYTHON_RELEASE=20261208 ./run.sh --version
QWORK_PYTHON_URL=https://mirror.internal/python.tar.gz ./run.sh serve
```

Windows 同理（cmd）：

```bat
set QWORK_NO_PYTHON=1
run.bat --version
```

## local pip，不碰系統 python

下載來的這支自帶 `pip`（`python -m pip` 直接可用），而且是隔離的：

- `python -m pip install <pkg>` 裝進 `bin/python-dist/lib/.../site-packages`，跟著目錄一起帶著跑。
- 系統的 `/usr/bin/python3` / `pip` 完全不受影響（實測 `pip show` 看不到可攜包）。
- 啟動殼會設 `PYTHONNOUSERSITE=1`，不讀 `~/.local` 的包，避免機器間互相污染。
- `pip` 的 cache 還是走預設（`~/.cache/pip`），那只是下載快取，重裝可丟，不算環境污染。

```sh
# 可攜 pip 示範（Linux）
./run.sh serve &   # 或任何讓啟動殼跑過一次的方式，先把 python 下下來
./bin/python-dist/bin/python3 -m pip install requests
./bin/python-dist/bin/python3 -c "import requests; print('ok')"
# 之後 agent 的 shell tool 跑 python script.py，命中的就是這支
```

Windows：`bin\python-dist\python.exe -m pip install requests`，一樣只寫進目錄裡。

## 為什麼這樣就能用到 ./bin/python

`qwork` 的 `shell` tool 是用 `os/exec` 直接起子程序，會繼承 `qwork` 進程的 `PATH`。
啟動殼先把 `./bin`（+ `python-dist/bin`）插到最前面，之後不管是你在 shell 裡打 `python`，
還是 agent 的 `shell` tool 去跑 `python script.py`，找到的都是可攜的那支。

```text
run.sh -> PATH=.../bin:.../python-dist/bin:... -> qwork -> shell tool -> python
                                                              ^^^^^^^^ 優先命中可攜版
```

驗證方式（Linux）：

```sh
./run.sh --version                       # 第一次會自動下載 python
./bin/python-dist/bin/python3 --version  # 應看到 3.12.16
PATH="./bin:./bin/python-dist/bin:$PATH" python3 --version  # 等同啟動殼做的事
```

Windows 同理，`run.bat` 會把 `bin\` + `bin\python-dist\` 插到最前面，`python` 優先命中可攜版。

## 帶 python 到沒環境的機器

兩種走法都可以：

1. **懶人版（推薦）**：整包拷過去，第一次 `./run.sh serve` 自動下載（要能連 GitHub）。
2. **預載版（沒網路的機器）**：在有網路的機器先跑一次 `./run.sh --version` 把 `bin/python-dist/` 生出來，再整包一起拷走。到新機器完全不用下載、不用安裝 python。

```sh
# 預載示範
./run.sh --version          # 生出 bin/python-dist/
cp -r my-work /usb/my-work  # 整包帶走（含 python-dist）
cd /usb/my-work && ./run.sh serve   # 新機器直接跑，不下載
```

注意：

- Linux 的 binary 有 glibc / musl 差異，`run.sh` 會自動偵測（Alpine → musl 版）。跨系列拷貝（Debian 打包 → Alpine 跑）請在目標系列重跑一次下載。
- Windows 注意 64 / 32 位元，`run.bat` 按 `%PROCESSOR_ARCHITECTURE%` 選包（AMD64 / ARM64）。舊 32 位元機請用 `QWORK_PYTHON_URL` 指到 `i686` 包。
- macOS 按 `uname -m` 選 `x86_64-apple-darwin` / `aarch64-apple-darwin`。
- 太大的 runtime（幾十 MB 的 python-dist）不要進 git，`.gitignore` 的 `/bin/` 已經擋掉，帶著跑用複製目錄就好，不是用 `git push` 帶。

## 跟 git 的關係

- `run.sh / run.bat / docs/ / Makefile` 要進 git（啟動邏輯 + 發行邏輯是程式的一部分）。
- `/bin/` 不進 git（裡面是 build 產物 + 可攜 runtime，太大且跟平台綁定）。
- `/dist/` 不進 git（發行包，`make dist / make zip` 生出來，靠複製目錄或 `.zip` 帶走）。
- 分發可攜包 = `make dist && make zip`，不要 `git archive` 手工湊。詳見 `docs/dist.md`。

## 常見問題

- **直接打 `./bin/qwork` 行不行？** 行，但那樣不會補 `PATH`、不會自動下載 python，會用到系統的 `python`。要可攜效果一律走 `run.sh / run.bat`。
- **啟動殼會改我的系統 PATH 嗎？** 不會，只改它自己跟它生出來的子程序，關掉就沒了。
- **PowerShell 呢？** 先用 `run.bat`，cmd 跟 PowerShell 都能叫 `.bat`。之後需要再補 `run.ps1`。
- **`bin/qwork` 不見了？** 啟動殼會明確報錯，不會靜靜 fallback 到別的版本。
- **下載很慢 / 沒網路？** 先在有網路的機器跑一次生出 `bin/python-dist/` 再整包拷走，或自建鏡像用 `QWORK_PYTHON_URL` 指過去。
- **想鎖死版本？** `QWORK_PYTHON_VERSION` + `QWORK_PYTHON_RELEASE` 寫死，或把 tarball 託管到內網用 `QWORK_PYTHON_URL`。
