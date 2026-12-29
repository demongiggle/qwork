# qwork — portable distribution builder
#
# Goal: produce a portable directory you can copy anywhere and use as-is
# just by copying qwork.toml.example to qwork.toml and editing it.
# Constitution reference: docs/constitution.md Articles 1, 2, 3
#   - dist/ is only written under the working directory, never system paths
#   - every package ships with run.sh / run.bat + bin/ + qwork.toml.example
#     (qwork.toml itself is NOT created; the user opts in by copying the example)
#
# Usage:
#   make build        build ./bin/qwork locally (handy for development)
#   make dist         build both linux + windows (default amd64)
#   make dist-linux   build only the linux package
#   make dist-windows build only the windows package
#   GOARCH=arm64 make dist   switch architecture (e.g. Apple Silicon Linux / ARM machines)
#   make zip          pack the two dist/ dirs into .zip archives (easy to carry via USB / cloud drive)
#   make clean        remove dist/ (does not touch any python you placed in bin/ yourself)
#
# Output layout (linux example):
#   dist/qwork-linux-amd64/
#     run.sh run.bat          launchers (prepend ./bin to PATH)
#     bin/qwork               main binary (windows: bin/qwork.exe)
#     qwork.toml.example      example config; copy it to qwork.toml and edit
#     README-DIST.txt         two-minute readme for whoever receives the package

# Official builds receive the validated Git tag from Actions.
VERSION ?= dev-$(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DIST_ROOT ?= dist
# Strip slashes that could appear in the version so zip names stay valid.
SAFE_VERSION := $(subst /,.,$(VERSION))

GOARCH ?= amd64
MODULE := ./cmd/qwork
LDFLAGS := -X main.version=qwork-release:$(SAFE_VERSION)

LINUX_DIR := $(DIST_ROOT)/qwork-linux-$(GOARCH)
WIN_DIR := $(DIST_ROOT)/qwork-windows-$(GOARCH)
LINUX_BIN := $(LINUX_DIR)/bin/qwork
WIN_BIN := $(WIN_DIR)/bin/qwork.exe

.PHONY: help build vet test dist dist-linux dist-windows zip clean

help:
	@echo "qwork $(SAFE_VERSION) (GOARCH=$(GOARCH))"
	@echo ""
	@echo "  make build         build ./bin/qwork locally"
	@echo "  make vet           go vet ./..."
	@echo "  make test          go test ./... -count=1"
	@echo "  make dist          build linux + windows packages into dist/"
	@echo "  make dist-linux    build only $(LINUX_DIR)/"
	@echo "  make dist-windows  build only $(WIN_DIR)/"
	@echo "  GOARCH=arm64 make dist   other arch, e.g. arm64"
	@echo "  make zip           pack the two dist/ dirs into .zip"
	@echo "  make clean         remove dist/"

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ./bin/qwork $(MODULE)

vet:
	go vet ./...

test:
	go test ./... -count=1

dist: dist-linux dist-windows
	@echo "[qwork] dist done:"
	@ls -d $(DIST_ROOT)/qwork-* 2>/dev/null

dist-linux: $(LINUX_BIN)

.PHONY: $(LINUX_BIN) $(WIN_BIN)

dist-windows: $(WIN_BIN)

# Each package directory is removed before rebuilding, so stale files from a
# previously run package (e.g. qwork.toml, sessions, workspace/) never survive
# into a fresh build. Copy out anything you need from the old package first.
# ---- linux package ----
$(LINUX_BIN): run.sh run.bat qwork.toml.example cmd/qwork/main.go $(shell find internal cmd -name '*.go' 2>/dev/null) $(wildcard internal/server/web/* internal/server/web/vendor/*)
	@rm -rf "$(LINUX_DIR)"
	@mkdir -p $(LINUX_DIR)/bin
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) go build -trimpath -ldflags "$(LDFLAGS)" -o $(LINUX_BIN) $(MODULE)
	cp run.sh $(LINUX_DIR)/run.sh
	cp run.bat $(LINUX_DIR)/run.bat
	cp qwork.toml.example $(LINUX_DIR)/qwork.toml.example
	@$(MAKE) --no-print-directory dist-readme DIST_DIR=$(LINUX_DIR) DIST_OS=linux DIST_ARCH=$(GOARCH)
	chmod 0755 $(LINUX_DIR)/run.sh $(LINUX_BIN)
	@echo "[qwork] linux package: $(LINUX_DIR)/ (cp qwork.toml.example qwork.toml, edit, then go)"

# ---- windows package ----
$(WIN_BIN): run.sh run.bat qwork.toml.example cmd/qwork/main.go $(shell find internal cmd -name '*.go' 2>/dev/null) $(wildcard internal/server/web/* internal/server/web/vendor/*)
	@rm -rf "$(WIN_DIR)"
	@mkdir -p $(WIN_DIR)/bin
	CGO_ENABLED=0 GOOS=windows GOARCH=$(GOARCH) go build -trimpath -ldflags "$(LDFLAGS)" -o $(WIN_BIN) $(MODULE)
	cp run.sh $(WIN_DIR)/run.sh
	cp run.bat $(WIN_DIR)/run.bat
	cp qwork.toml.example $(WIN_DIR)/qwork.toml.example
	@$(MAKE) --no-print-directory dist-readme DIST_DIR=$(WIN_DIR) DIST_OS=windows DIST_ARCH=$(GOARCH)
	chmod 0755 $(WIN_DIR)/run.sh
	@echo "[qwork] windows package: $(WIN_DIR)/ (cp qwork.toml.example qwork.toml, edit, then go)"

# Readme written for whoever receives the package (shared by linux/windows; covers both invocations).
dist-readme:
	@printf '%s\n' \
	"qwork $(SAFE_VERSION) portable package ($(DIST_OS)-$(DIST_ARCH))" \
	"" \
	"Copy this whole directory anywhere and it works; settings travel with the" \
	"directory and are never written into system paths." \
	"See docs/constitution.md (only in the original repo, this package keeps the summary):" \
	"  working directory = wherever you run it; config is read only from ./qwork.toml." \
	"" \
	"1) Configure (do this first, it only takes a minute)" \
	"   - cp qwork.toml.example qwork.toml, then edit it: [provider] name / model / api_key_path" \
	"   - openai without api_key_path reads OPENAI_API_KEY" \
	"   - opencode-go without api_key_path reads OPENCODE_API_KEY / QWORK_API_KEY" \
	"   - or set api_key_path to a one-line key file (linux/windows, read at startup, beats env)" \
	"   - ollama needs no key, base_url defaults to http://127.0.0.1:11434" \
	"   - ChatGPT sign-in and saving API keys in Manage providers use the OS credential store." \
	"     Windows includes Credential Manager. Linux (including WSL) needs a session D-Bus" \
	"     and an unlocked default Secret Service keyring. On Ubuntu with a GUI, if missing, run" \
	"       sudo apt install gnome-keyring seahorse" \
	"     Then run seahorse as your regular user to create or unlock the default password keyring." \
	"   - use migrate-keys for older settings and keep key files out of shared directories" \
	"" \
	"2) Run it (the web UI is the main act)" \
	"   Linux:   ./run.sh serve   # opens http://127.0.0.1:7788, chat in your browser" \
	"            ./run.sh --version" \
	"            ./run.sh \"hello qwork\"   # one-shot CLI still works" \
	"            ./run.sh -provider ollama -model llama3.1 serve" \
	"            ./run.sh update   # official portable releases only" \
	"   Windows: run.bat serve" \
	"            run.bat update" \
	"            run.bat --version" \
	"" \
	"   Official servers install updates at startup and hourly. Restart when prompted." \
	"   Updates refresh run.sh and run.bat. Previous scripts are saved in bin/.qwork-update/." \
	"   Turn off automatic updates in Settings > Software Update." \
	"   Always go through run.sh / run.bat, do not invoke the binary under bin/ directly;" \
	"   the executable prepends ./bin to PATH." \
	"   Chat history lives in ./.qwork/sessions/ and travels with the directory." \
	"" \
	"3) Bundled python (for machines without a dev environment, auto-downloaded)" \
	"   - First ./run.sh serve / run.bat serve auto-downloads standalone python3" \
	"     into bin/python-dist/ (bundled pip; installs stay inside the directory," \
	"     system python untouched)." \
	"   - Offline machine: run ./run.sh --version once on a connected machine to" \
	"     pre-fetch bin/python-dist/, then copy the whole package over; no download needed." \
	"   - Your own bin/python is respected too; existing installs are not overwritten." \
	"   - QWORK_NO_PYTHON=1 disables auto-download; QWORK_PYTHON_URL points at an internal mirror." \
	"   - Linux glibc/musl is auto-detected by qwork; Windows arch is auto-selected." \
	"" \
	"4) Offline shell" \
	"   - Linux needs /usr/bin/bwrap and user namespaces. Windows uses AppContainer." \
	"   - Shell is disabled if isolation fails. PyPI installs are shared across chats." \
	"   - Keep keys outside workspace, tmp, tools and bin/python-dist." \
	"   - Known Windows issue: ALL APPLICATION PACKAGES can allow extra file reads." \
	"   - CLI uses workspace/.cli and tmp/.cli. Move older CLI inputs there manually." \
	"" \
	"Layout:" \
	"  run.sh run.bat       launchers" \
	"  workspace/           inputs, generated code and results (created at runtime)" \
	"  tmp/                 temporary agent files (created at runtime)" \
	"  tools/               reusable LLM-authored scripts (created at runtime)" \
	"  bin/qwork[.exe]      main binary" \
	"  bin/python-dist/     auto-downloaded standalone python (with pip, optional)" \
	"  qwork.toml.example   example config; copy to qwork.toml and edit" \
	> "$(DIST_DIR)/README-DIST.txt"
	@echo "[qwork] README: $(DIST_DIR)/README-DIST.txt"

zip: dist
	python3 scripts/package.py "$(DIST_ROOT)" "$(SAFE_VERSION)" "$(GOARCH)"

clean:
	rm -rf dist
	@echo "[qwork] cleaned dist/ (any python you placed in ./bin stays put)"
