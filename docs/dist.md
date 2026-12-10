# 發行可攜包（make dist）

> 位階：憲法（`constitution.md`）之下，`portable-bin.md` 的兄弟。
> 憲法說整包目錄帶著跑，這份規定「要帶走的那包」怎麼生出來。

## 一句話

```sh
make dist
# 得到 dist/qwork-linux-amd64/ + dist/qwork-windows-amd64/
# 拷貝其中一包到別台機器，改 qwork.toml 就能用
```

## 目標一覽

```text
make build         本機編到 ./bin/qwork（開發用，版本自動跟 git describe）
make vet           go vet ./...
make test          go test ./... -count=1
make dist          同時產 linux + windows（預設 GOARCH=amd64）
make dist-linux    只產 dist/qwork-linux-amd64/
make dist-windows  只產 dist/qwork-windows-amd64/
GOARCH=arm64 make dist   換架構（例如 ARM 伺服器、樹莓派、Apple Silicon 的 Linux VM）
make zip           把 dist/ 兩包壓成 .zip（python3 內建壓，不用裝 zip）
make clean         清掉 dist/（不會動你手放進 bin/ 的 python）
```

版本號從 `git describe --tags --always --dirty` 來，經 `-X main.version=...`
灌進 binary，所以 `run.sh --version` 看到的是打包當下的版本。
沒 git 的環境會 fallback 成 `v0.3.0`。

## 產出長什麼樣

```text
dist/qwork-linux-amd64/
  run.sh run.bat          啟動殼（跟 repo 根同一份，直接 cp 過去）
  bin/qwork               主程式（CGO_ENABLED=0，static，最好吃）
  qwork.toml              開箱即用：從 qwork.toml.example 複製出來的，直接改
  qwork.toml.example      範例留底
  README-DIST.txt         給拿到包的人看的兩分鐘說明（make 自動產生）

dist/qwork-windows-amd64/
  同上，只是主程式是 bin/qwork.exe，啟動用 run.bat
```

`qwork.toml` 第一次 `make dist` 會幫你建好，之後重跑不會蓋掉你
已經改過的值（`if [ ! -f .../qwork.toml ]`）。要重製範例就刪掉再跑一次。

## 拷貝即用流程

```sh
# 1. 在有 Go 的機器上打包
make dist

# 2. 拷貝其中一包（不要整包 dist/ 都拷，挑對方 OS 的那個）
cp -r dist/qwork-linux-amd64 /tmp/demo-work
# 或壓好的：dist/qwork-<版本>-linux-amd64.zip

# 3. 到新機器（免 Go、免 python 也行），改設定
cd /tmp/demo-work
vim qwork.toml        # 填 [provider] api_key，或改用 ollama

# 4. 跑（一律走啟動殼，才有 ./bin PATH）
./run.sh "hello qwork"
./run.sh --version
```

Windows 同理，用 `run.bat`。

## 自帶 python

跟 `portable-bin.md` 同一招，而且是**自動的**：發出去的包第一次
`./run.sh serve` / `run.bat serve` 就會自己把 standalone python 下到
`bin/python-dist/`，免 Go、免 python 也能開跑（只要能連 GitHub）。

```sh
# 沒網路的機器：先在有網路處預載，再整包帶走
cd dist/qwork-linux-amd64
./run.sh --version   # 生出 bin/python-dist/（自帶 pip）
cd ../..
cp -r dist/qwork-linux-amd64 /usb/my-work
# 到新機器：直接跑，不下載
cd /usb/my-work && ./run.sh serve
```

之後 `shell` tool 跑 `python script.py` 會先命中可攜版，
因為 `run.sh / run.bat` 已經把 `./bin` + `python-dist/bin` 插到 `PATH` 最前面。
`pip install` 只寫進 `bin/python-dist/...`，不碰系統 python。
驗證：`./run.sh` 起起來後，`./bin/python-dist/bin/python3 --version` 應看到 3.12.16。

舊手動做法（`cp python3 bin/python`）照樣認：啟動殼看到
`bin/python` 已存在就不下載、不覆寫。

注意：

- Linux 有 glibc / musl 差異（Debian/Ubuntu 是一家，Alpine 是另一家），
  盡量在跟目標同系列的系統上 `make dist-linux`。
- Windows 注意 64/32 位元，`GOARCH=amd64` 是主流，舊機器才需要 `386`
  （屆時 `make` 變數要自己擴，這版只保證 amd64 + arm64）。
- 太大的 runtime 不要進 git：`/dist/` 已在 `.gitignore`，
  `/bin/` 也是。分發用複製目錄或 `.zip`，不用 `git push` 帶。

## 跟 git 的關係

- 進 git：`Makefile`、`run.sh`、`run.bat`、`docs/`、`qwork.toml.example`。
- 不進 git：`/bin/`（build 產物 + 可攜 runtime）、`/dist/`（發行包）、
  `/qwork.toml`（有 key 的真設定）、`/.qwork/`（執行期產出）。
- 要發版：`make dist && make zip`，把 `dist/*.zip` 丟 release 或 USB，
  不要把 binary 直接 commit 進 repo。
