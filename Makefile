# qwork — portable distribution builder
#
# 目標：產出「整包拷走、改 qwork.toml 就能用」的可攜目錄。
# 憲法對應：docs/constitution.md 第 1、2、3 條
#   - dist/ 只寫在工作目錄底下，不碰系統路徑
#   - 產出的每一包自帶 run.sh / run.bat + bin/ + qwork.toml
#
# 用法：
#   make build        本機編到 ./bin/qwork（方便開發）
#   make dist         同時產 linux + windows（預設 amd64）
#   make dist-linux   只產 linux 包
#   make dist-windows 只產 windows 包
#   GOARCH=arm64 make dist   改架構（例如 Apple Silicon Linux / ARM 機器）
#   make zip          把 dist/ 裡的兩包再壓成 .zip（方便 USB / 雲端硬碟帶走）
#   make clean        清掉 dist/（不碰你手動放進 bin/ 的 python）
#
# 產出佈局（以 linux 為例）：
#   dist/qwork-linux-amd64/
#     run.sh run.bat          啟動殼（把 ./bin 插到 PATH 最前面）
#     bin/qwork               主程式（windows 版是 bin/qwork.exe）
#     qwork.toml              直接改這份就能用（從 example 複製出來的）
#     qwork.toml.example      範例留底
#     README-DIST.txt         給拿到這包的人看的兩分鐘說明

# 版本：優先用 git describe，沒 git（例如直接解壓 tarball）就用 fallback。
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo v0.3.0)
# 去掉可能出現在檔名裡的斜線，避免 zip 名壞掉。
SAFE_VERSION := $(subst /,.,$(VERSION))

GOARCH ?= amd64
MODULE := ./cmd/qwork
LDFLAGS := -X main.version=$(SAFE_VERSION)

LINUX_DIR := dist/qwork-linux-$(GOARCH)
WIN_DIR := dist/qwork-windows-$(GOARCH)
LINUX_BIN := $(LINUX_DIR)/bin/qwork
WIN_BIN := $(WIN_DIR)/bin/qwork.exe

.PHONY: help build vet test dist dist-linux dist-windows zip clean

help:
	@echo "qwork $(SAFE_VERSION) (GOARCH=$(GOARCH))"
	@echo ""
	@echo "  make build         本機編到 ./bin/qwork"
	@echo "  make vet           go vet ./..."
	@echo "  make test          go test ./... -count=1"
	@echo "  make dist          產 linux + windows 兩包到 dist/"
	@echo "  make dist-linux    只產 $(LINUX_DIR)/"
	@echo "  make dist-windows  只產 $(WIN_DIR)/"
	@echo "  GOARCH=arm64 make dist   換架構，例如 arm64"
	@echo "  make zip           把 dist/ 兩包壓成 .zip"
	@echo "  make clean         清掉 dist/"

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ./bin/qwork $(MODULE)

vet:
	go vet ./...

test:
	go test ./... -count=1

dist: dist-linux dist-windows
	@echo "[qwork] dist done:"
	@ls -d dist/qwork-* 2>/dev/null

dist-linux: $(LINUX_BIN)

dist-windows: $(WIN_BIN)

# ---- linux 包 ----
$(LINUX_BIN): run.sh run.bat qwork.toml.example cmd/qwork/main.go $(shell find internal cmd -name '*.go' 2>/dev/null)
	@mkdir -p $(LINUX_DIR)/bin
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) go build -trimpath -ldflags "$(LDFLAGS)" -o $(LINUX_BIN) $(MODULE)
	cp run.sh $(LINUX_DIR)/run.sh
	cp run.bat $(LINUX_DIR)/run.bat
	cp qwork.toml.example $(LINUX_DIR)/qwork.toml.example
	@if [ ! -f $(LINUX_DIR)/qwork.toml ]; then cp qwork.toml.example $(LINUX_DIR)/qwork.toml; fi
	@$(MAKE) --no-print-directory dist-readme DIST_DIR=$(LINUX_DIR) DIST_OS=linux DIST_ARCH=$(GOARCH)
	chmod +x $(LINUX_DIR)/run.sh $(LINUX_BIN)
	@echo "[qwork] linux包: $(LINUX_DIR)/ (改 $(LINUX_DIR)/qwork.toml 就能用)"

# ---- windows 包 ----
$(WIN_BIN): run.sh run.bat qwork.toml.example cmd/qwork/main.go $(shell find internal cmd -name '*.go' 2>/dev/null)
	@mkdir -p $(WIN_DIR)/bin
	CGO_ENABLED=0 GOOS=windows GOARCH=$(GOARCH) go build -trimpath -ldflags "$(LDFLAGS)" -o $(WIN_BIN) $(MODULE)
	cp run.sh $(WIN_DIR)/run.sh
	cp run.bat $(WIN_DIR)/run.bat
	cp qwork.toml.example $(WIN_DIR)/qwork.toml.example
	@if [ ! -f $(WIN_DIR)/qwork.toml ]; then cp qwork.toml.example $(WIN_DIR)/qwork.toml; fi
	@$(MAKE) --no-print-directory dist-readme DIST_DIR=$(WIN_DIR) DIST_OS=windows DIST_ARCH=$(GOARCH)
	chmod +x $(WIN_DIR)/run.sh
	@echo "[qwork] windows包: $(WIN_DIR)/ (改 $(WIN_DIR)\\qwork.toml 就能用)"

# 產給拿到包的人看的說明（linux/windows 共用一份，裡面兩種跑法都寫）。
dist-readme:
	@printf '%s\n' \
	"qwork $(SAFE_VERSION) 可攜包 ($(DIST_OS)-$(DIST_ARCH))" \
	"" \
	"這包整包拷走就能用，設定跟著目錄走，不寫系統各地。" \
	"詳見 docs/constitution.md（原始 repo 才有，本包只留重點）：" \
	"  工作目錄 = 你在哪裡執行，哪裡就是家；設定只讀 ./qwork.toml。" \
	"" \
	"1) 改設定（多久都行，先改這個）" \
	"   - 編輯 qwork.toml：[provider] name / model / api_key" \
	"   - openai 沒填 api_key 會去讀 OPENAI_API_KEY" \
	"   - opencode-go 沒填會去讀 OPENCODE_API_KEY / QWORK_API_KEY" \
	"   - ollama 免 key，base_url 預設 http://127.0.0.1:11434" \
	"   - qwork.toml 有 key，跟著目錄一起被帶著跑，分享前記得清 key" \
	"" \
	"2) 跑起來（web 是主角）" \
	"   Linux:   ./run.sh serve   # 開 http://127.0.0.1:7788，瀏覽器打開聊" \
	"            ./run.sh --version" \
	"            ./run.sh \"hello qwork\"   # CLI 單發也還能用" \
	"            ./run.sh -provider ollama -model llama3.1 serve" \
	"   Windows: run.bat serve" \
	"            run.bat --version" \
	"" \
	"   一律走 run.sh / run.bat，不要直接打 bin/ 底下的 binary，" \
	"   啟動殼會把 ./bin 放到 PATH 最前面。" \
	"   聊天紀錄存在 ./.qwork/sessions/，跟著目錄走。" \
	"" \
	"3) 自帶 python（給沒開發環境的機器，自動下載）" \
	"   - 第一次 ./run.sh serve / run.bat serve 會自動下載 standalone python3" \
	"     到 bin/python-dist/（自帶 pip，裝包只寫進目錄裡，不碰系統 python）。" \
	"   - 沒網路的機器：先在有網路處跑一次 ./run.sh --version 預載出" \
	"     bin/python-dist/ 再整包拷走，到新機器直接跑，不用再下載。" \
	"   - 你自己丟進 bin/python 的也照樣認，有就不覆寫。" \
	"   - QWORK_NO_PYTHON=1 可關掉自動下載，QWORK_PYTHON_URL 可指內網鏡像。" \
	"   - Linux glibc/musl 由啟動殼自動選；Windows 按 ARCH 自動選。" \
	"" \
	"佈局：" \
	"  run.sh run.bat       啟動殼" \
	"  bin/qwork[.exe]      主程式" \
	"  bin/python-dist/     自動下載的 standalone python（含 pip，可選）" \
	"  qwork.toml           直接改這份" \
	"  qwork.toml.example   範例留底" \
	> "$(DIST_DIR)/README-DIST.txt"
	@echo "[qwork] README: $(DIST_DIR)/README-DIST.txt"

zip: dist
	@python3 -c "import shutil, pathlib; v='$(SAFE_VERSION)'; a='$(GOARCH)'; shutil.make_archive(f'dist/qwork-{v}-linux-{a}', 'zip', root_dir='dist', base_dir=f'qwork-linux-{a}'); shutil.make_archive(f'dist/qwork-{v}-windows-{a}', 'zip', root_dir='dist', base_dir=f'qwork-windows-{a}')"
	@echo "[qwork] zips:"
	@ls -lh dist/*.zip

clean:
	rm -rf dist
	@echo "[qwork] cleaned dist/ (./bin 底下你手放的 python 不會動)"
