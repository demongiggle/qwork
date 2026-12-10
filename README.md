# qwork — 本機端 AI 工作台

> 一支跑在本機的 client-server 程式：所有運算邏輯都在這支程式裡，
> 瀏覽器只用 `localhost` 連上來操作。介面先參考 ChatGPT。

從 [qcode](https://github.com/DemonGiggle/qcode) `@ a0ec122` 萃取出來的
核心 loop + 基本 tool call，現在已長成 server + web（單一 binary，瀏覽器走 localhost）。

> 憲法先行：本產品最高原則見 [`docs/constitution.md`](./docs/constitution.md) ——
> 整包目錄帶著跑，設定和產出只長在工作目錄裡，不散到系統各地。

## 產品概念

```text
+------------------+     localhost      +------------------+
|  qwork (本機)    |  <-------------->  |  瀏覽器 (thin)    |
|                  |   http://         |                    |
|  agent loop      |   127.0.0.1:7788  |  多個聊天紀錄      |
|  tools           |                   |  像 ChatGPT 那樣   |
|  provider 連線   |                   |  左側列表 + 右側對話 |
|  工作目錄 = cwd  |                   |                    |
+------------------+                   +------------------+
```

- **本機運算**：agent 推理、tool 執行（read / write / shell）、provider
  呼叫全部在 `qwork` 這個 binary 裡面跑，不依賴外部服務。
- **瀏覽器只是殼**：用 `localhost` 連線，沒有後端雲，關掉 `qwork`
  就什麼都沒有了。
- **工作目錄 = 整包帶著跑**：在哪個目錄下執行 `qwork`，那個目錄就是工作目錄。
  設定只讀 `./qwork.toml`，產出只寫 `./.qwork/`，不碰 `~/.config` 這類系統路徑。
  tools 的 read / write / shell 全部鎖在這個目錄底下。詳見憲法。
- **多個聊天紀錄**：web 介面像 ChatGPT，左邊一排歷史對話，
  右邊是當前對話，可以開新話題、切換、繼續聊。

## Web 介面（先參考 ChatGPT）

```text
+--------+----------------------------------+
| 新對話 |  當前對話標題              ...   |
+--------+----------------------------------+
| 搜尋   |                                  |
|-------- |  user: 幫我看一下這個 repo      |
| 對話 1 |                                  |
| 對話 2 |  assistant: 好，這是結構 ...     |
| 對話 3 |  [tool: read go.mod]             |
| ...    |                                  |
|        |  > 輸入框 ................ [送出] |
+--------+----------------------------------+
```

第一版已上線（詳見 `docs/server.md`）：

- 左側：對話列表 + 開新對話 + 切換 + 搜尋（前端過濾）
- 右側：訊息串 + 輸入框 + 送出（`Enter` 送出，`Shift+Enter` 換行）
- 串流輸出：SSE `delta / tool_start / tool_end / done`（provider 回什麼就即時顯示什麼）
- 改名、刪除已有；code block 簡易渲染（``` + `inline`，無高亮）已有
- 之後再加：code 高亮、搜尋後端化、多選刪除

## Server

單一 binary，同時是：

```text
cmd/qwork            進入點
  ├─ http server     127.0.0.1:7788，serve 內嵌 web + /api
  ├─ agent loop      internal/agent（已從 qcode 搬過來）
  ├─ tools           internal/tools（read / write / shell）
  └─ provider        internal/llm（先 echo stub，之後接 qcode）
```

現在 CLI + server + web 全通：

- [x] core loop + tool call，可 compile、可跑
- [x] config 檔讀取（`qwork.toml`，只留需要的四段）
- [x] 真實 provider（`openai` chat-completions + `ollama` 原生 `/api/chat` + `opencode-go` chat-completions，從 qcode 拷貝簡化）
- [x] http server + 內嵌 web 靜態檔（`internal/server/web/`，`go:embed`，無 CDN）
- [x] 多對話 sessions API + 存檔（`./.qwork/sessions/<id>.json`，SSE 串流）

## Provider（從 qcode 拷貝）

qcode 那邊 `internal/llm` 已經支援的，之後照順序搬過來：

```text
ollama       本機模型，開發時最方便
openai       Responses API 為主
gemini       原生 + OpenAI 相容兩種
chatgpt      Codex 帳號體系
opencode-go  相容層
```

`qwork` 先不全搬，第一批 `openai + ollama + opencode-go` 把
server → agent → provider 這條路打通，其他再慢慢加。

`opencode-go` 目前只走 `/chat/completions`（跟 `openai` 同 wire，附
`User-Agent: qwork` + `x-opencode-session`）。qcode 那邊部分 model 會走
`/responses` / `/messages`，這段還沒搬，`OpenCodeGoRoute()` 只留查表提醒。

## Config（只留現在需要的）

先用一個簡單 TOML，不學 qcode 那整套，只留四樣：
server 要聽哪裡、provider 用哪家、model 用哪顆、key 去哪找。

可攜式規則：預設只讀 `./qwork.toml`，沒有家目錄 fallback。
`-config` 可明確指到別處，那是例外不是預設。

```toml
# qwork.toml（放在執行目錄下）

[server]
listen = "127.0.0.1:7788"

[agent]
max_steps = 32

[provider]
name = "openai"      # 先只支援 openai / ollama
model = "gpt-5-mini"
api_key = ""         # 沒填就去讀 OPENAI_API_KEY
base_url = ""        # 沒填就用預設，有填就蓋掉（給 ollama / 自架用）
```

說明：

- `server.listen`：預設只聽本機，不對外開。要改 port 改這裡就好。
- `agent.max_steps`：一個 prompt 最多讓模型轉幾圈，對應現在
  CLI 的 `-maxsteps`。
- `provider.name / model`：之後直接對應 qcode 的 provider kind。
- `api_key / base_url`：空字串 = 用預設 / 環境變數，有填 = 蓋掉。
  qcode 那套多層 config、profiles、thinking、redaction 全部先不搬。

## 目前目錄

```text
docs/constitution.md       憲法：整包帶著跑，位階最高，先看這份
docs/server.md             web + server + sessions：跑法、API、檔案格式、可攜注意
docs/portable-bin.md       可攜 ./bin 說明：啟動殼怎麼補 PATH、怎麼帶 python
docs/dist.md               發行可攜包：make dist / zip 產出佈局、拷貝即用流程
Makefile                   發行線：build / dist-linux / dist-windows / zip / clean
run.sh / run.bat           啟動殼：把 ./bin 放到 PATH 最前面再啟動（Linux / Windows）
bin/                       可攜工具家：qwork + python 等，不進 git，靠複製目錄帶著跑
cmd/qwork/main.go        進入點：有 prompt 跑 CLI，`serve` 或無 prompt 跑 web server
internal/agent/          core loop（system/user/tool 迴圈、maxSteps、
                         相同 tool 連打 x3 擋掉、call_<step>_<idx> 補 id、
                         SetHistory + tool observer 給 server 用）
internal/sessions/       多對話存檔（./.qwork/sessions/<id>.json，可攜 file-store）
internal/server/         localhost http + 內嵌 web（go:embed）+ sessions API + SSE
internal/server/web/     前端三件套：index.html + app.js + style.css（vanilla，無 CDN）
internal/config/         qwork.toml 讀取（server/agent/provider 三段，零依賴手寫小 parser）
internal/llm/            Provider 介面 + echo（免 key 可跑）+ openai（chat-completions）
                         + ollama（原生 /api/chat）+ opencode-go + NewProvider 工廠
internal/tools/          read / write / shell（鎖在 root 下，shell 30s timeout）
.qwork/                  執行期產出（sessions/ 已接，logs/ tmp/ 預留，不進 git）
```

## Build & run（web 是主角，CLI 還在）

開發時走 `make`（版本自動跟 `git describe`）：

```sh
make build   # = CGO_ENABLED=0 go build -o ./bin/qwork ./cmd/qwork
make vet
make test
cp qwork.toml.example qwork.toml   # 沒這個檔就用 echo stub 跑

# 可攜啟動：一律走 run.sh（Linux）/ run.bat（Windows），
# 它們會把 ./bin 放到 PATH 最前面再啟動，詳見 docs/portable-bin.md

# --- web（主流程）---
./run.sh serve                       # 讀 ./qwork.toml，開 http://127.0.0.1:7788
./run.sh serve -listen 127.0.0.1:8899
./run.sh -provider ollama -model llama3.1 serve
# 沒 prompt 在終端機直接打 ./run.sh 也會進 serve（web 才是產品本體）

# --- CLI 單發（有 prompt 就是 CLI）---
./run.sh "hello qwork"
./run.sh -maxsteps 10 -root /tmp/ws "read go.mod"
echo "hi" | ./run.sh
./run.sh -config ./qwork.toml -provider ollama -model llama3.1 "hi"
```

要帶到沒環境的機器，用發行包（詳見 `docs/dist.md`）：

```sh
make dist    # 產 dist/qwork-linux-amd64/ + dist/qwork-windows-amd64/
make zip     # 再壓成 dist/qwork-<版本>-<os>-amd64.zip，方便帶走

# 拷其中一包走，改設定就能用：
cp -r dist/qwork-linux-amd64 /tmp/demo-work
cd /tmp/demo-work
vim qwork.toml      # 填 api_key 或切 ollama
./run.sh serve      # 開 web，瀏覽器開 http://127.0.0.1:7788
./run.sh "hello qwork"   # CLI 單發也還能用
```

直接打 `./bin/qwork` 也能跑，但不會補 `PATH`，
要用到 `./bin/python` 這類自帶工具時請走 `run.sh / run.bat`。

provider 說明（`internal/llm` 從 qcode 簡化拷貝）：

```text
echo    免 key，本機假回覆，沒 config 時的預設
openai  POST {base}/chat/completions，api_key 沒填就讀 OPENAI_API_KEY
ollama  POST {base}/api/chat stream:false，預設 http://127.0.0.1:11434，免 key
```

server 版用法（已實現）：

```sh
./run.sh serve             # 在當前目錄啟動，讀 ./qwork.toml
open http://127.0.0.1:7788 # 瀏覽器打開聊（詳見 docs/server.md）
```
