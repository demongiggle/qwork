# qwork — 把 AI 工作桌裝進一個資料夾，帶著走

> 一支程式，就是一整間工作室。
> 所有運算都在你的電腦上跑，瀏覽器只是走 `localhost` 開門進來。
> 你在哪個資料夾啟動它，那裡就是它的家 — 設定、對話、產出，全部跟著目錄走。

`qwork` 是一個本機端的 client-server 程式：同一個 binary 裡面，
同時住了 `http server + agent 迴圈 + tools + provider 連線`。
你用熟悉的 ChatGPT 式介面跟它聊天，它在背後幫你讀檔、寫檔、跑指令、問模型。

源自 [qcode](https://github.com/DemonGiggle/qcode) `@ a0ec122` 的核心迴圈，
現在已經長成「單一 binary + 瀏覽器走 localhost」的完整產品。

> 家規只有一條：整包目錄帶著跑。
> 細節寫在 [`docs/constitution.md`](./docs/constitution.md)，動手前先看它。

---

## 這是什麼？一句話版

```text
你帶著走的資料夾          你的瀏覽器（只走 localhost）
+------------------+     http://127.0.0.1:7788     +------------------+
|  qwork（本機）   |  <------------------------>  |  薄薄的一層殼      |
|  會想事情的腦    |                              |  左邊：多段對話    |
|  會做事的手      |                              |  右邊：正在聊的事  |
|  會連模型的嘴    |                              |  長得像 ChatGPT    |
|  工作目錄 = 你在 |                              |  關掉 qwork 就什麼 |
|  哪裡啟動它      |                              |  都不剩            |
+------------------+                              +------------------+
```

- **運算全在本機**：推論、讀寫檔、跑 shell、連 provider，全在 `qwork` 這支程式裡，沒有雲端後台。關掉它，就乾淨了。
- **瀏覽器只是遙控器**：UI 是內嵌在 binary 裡的靜態網頁（vanilla JS，無 CDN，斷網也能開），跟 server 同源，不用帳號。
- **工作目錄就是家**：在哪裡執行，哪裡就是工作區。設定只讀 `./qwork.toml`，產出只寫 `./.qwork/`，絕不碰 `~/.config` 那類系統路徑。tools 的讀寫也鎖在這裡。
- **多段對話**：左邊是對話列表，右邊是當下這段，開新話題、切換、繼續聊，跟 ChatGPT 一樣的手感。

---

## 為什麼你會想用它？

**1. 拿到就能跑，不用架環境**
開發用 `make build`，要帶走用 `make dist`。
產出的 `dist/qwork-linux-amd64/` 或 `dist/qwork-windows-amd64/` 整包拷走，
`cp qwork.toml.example qwork.toml` 改一改，`./run.sh serve` 就開工了。
第一次啟動還會自動幫你抓可攜式 `python 3.12.16（含 pip）` 到 `./bin/`，
沒開發環境的機器也能跑，`pip install` 只裝進目錄裡，不污染系統 python。

**2. 熟悉的聊天手感，背後是會做事的 agent**
`Enter` 送出、`Shift+Enter` 換行，對話用 SSE 一段段長出來。
模型想看檔案、改檔案、跑指令，你會在畫面上看到一行
`Calling tool: read …`，結果收在黃色虛線框裡，過程全透明。

**3. 模型自己選，key 跟著目錄走**
內建四種後端：免 key 的 `echo`（沒設定時的試跑樁）、
`openai`（`POST {base}/chat/completions`）、
`ollama`（原生 `POST {base}/api/chat`，預設 `http://127.0.0.1:11434`，免 key）、
`opencode-go`（相容層，預設 `kimi-k3`，會送 `User-Agent: qwork`）。
`qwork.toml` 沒填 key 就自動讀 `OPENAI_API_KEY` / `OPENCODE_API_KEY` / `QWORK_API_KEY`。
想省 token 就調 `thinking_level`（`off / minimal / low / medium / high / xhigh`）。

**4. 設定只有一檔，誠實不藏招**
沒有多層 config、沒有 profiles，就是一個手寫小 parser 讀懂的 `qwork.toml`：

```toml
[server]
listen = "127.0.0.1:7788"

[agent]
max_steps = 32

[provider]
name = "openai"      # echo / openai / ollama / opencode-go
model = "gpt-5-mini"
api_key = ""         # 空字串 = 去讀環境變數
base_url = ""        # 空字串 = 用預設，要接自架就填這裡
thinking_level = ""  # 空字串 = 預設，調推理力道用
```

未知欄位直接報錯，不讓你寫錯還以為有生效。
`qwork.toml` 有 key 所以不進 git，只有範例進 git — 要分享目錄前記得先清 key。

---

## 30 秒上手

```sh
# 開發機
make build
cp qwork.toml.example qwork.toml   # 沒這檔也能跑，會用 echo 樁先頂著
./run.sh serve
# 打開 http://127.0.0.1:7788，開始聊天

# 換模型，一行搞定
./run.sh -provider ollama -model llama3.1 serve
./run.sh -provider openai "hello qwork"   # 有 prompt 就是單發 CLI
echo "hi" | ./run.sh                       # 管線也能吃

# 帶到沒環境的機器
make dist              # 一次產出 linux + windows 兩包
make zip               # 再壓成 .zip 好帶走
cp -r dist/qwork-linux-amd64 /tmp/demo-work
cd /tmp/demo-work
cp qwork.toml.example qwork.toml
vim qwork.toml         # 填 api_key，或切 ollama
./run.sh serve
```

啟動時它會老實告訴你現在是誰、在哪裡：

```text
qwork v0.3.0 serving on http://127.0.0.1:7788  (workdir=. provider=openai model=gpt-5-mini)
open http://127.0.0.1:7788 in your browser (localhost only)
```

Windows 一樣，只是換成 `run.bat serve` / `run.bat --version`。
永遠走 `run.sh / run.bat` 啟動 — 它們會先把 `./bin` 插到 `PATH` 最前面，
這樣 `shell` 工具跑 `python script.py` 命中的才是你帶著走的那支 python。

---

## 長這樣：ChatGPT 式介面，但住在 localhost

```text
+--------+----------------------------------+
| + New  |  目前這段的標題        改名/刪除 |
+--------+----------------------------------+
| 搜尋   |                                  |
|--------|----------------------------------|
| 對話 1 |  you: 幫我看一下這個 repo        |
| 對話 2 |                                  |
| 對話 3 |  assistant: 好，這是結構…        |
| ...    |  [tool: read go.mod]             |
|        |                                  |
|        |  > 輸入框 .............. [Send]  |
+--------+----------------------------------+
```

- 左欄：`+ New chat`、搜尋（前端過濾）、對話列表（最新在最上面）、底部顯示 `provider/model`。
- 右欄：標題 + 改名/刪除、訊息流、輸入框。
- 串流：送出後先看到文字一段段長出來，有 tool 呼叫就插一行，跑完重繪完整 transcript。
- 渲染：純前端 `renderLite`（```` ``` ```` 區塊 + `` `inline` `` + 換行），無高亮、無 CDN，離線可用。
- 檔名即 id：每段對話就是 `./.qwork/sessions/<id>.json` 一個檔，
  `id` 只允許 `[A-Za-z0-9_-]`，亂寫檔名會被靜靜跳過 — 所以別手動改檔名。

---

## 它會幫你做事：小而緊的 agent + 三支工具

每個 prompt 最多繞 `max_steps`（預設 32）圈：
模型說話 → 要工具就跑工具 → 結果丟回去 → 直到模型給出最終答案。
同一個 tool + 同一組參數連打 3 次就喊停，避免鬼打牆；
工具要補 id 就補 `call_<step>_<idx>`；
`SetHistory` 讓斷掉的對話回來還能接著聊。

工具只有三支，全部鎖在工作目錄裡，`../`、`/etc/passwd`、`C:\Windows` 這類外跳一律擋掉：

```text
read   讀檔（path / offset / limit，預設 200 行，大檔 64K 截斷）
write  建檔/覆寫（path / content，自動建父目錄）
shell  跑指令（command，合併輸出，30 秒超時，截斷 64K）
       Unix 走 sh，Windows 走原生 cmd.exe，跑在工作目錄裡，繼承啟動器的 PATH
```

除錯看 `stderr` 就好，每個請求、每段對話、每個 model round、
每支工具的起止都有一行（`internal/qlog` 管的，絕不印 `api_key`，
prompt 只印前 120 字预览，完整內容只在 session 檔和 SSE 裡）：

```text
[qwork:server] init version=... workdir=. provider=ollama model=llama3.1
[qwork:http] POST /api/sessions -> 200 (2ms)
[qwork:chat] start session=... prompt="hello…" history=1
[qwork:tool] start name=read id=call_1_1 args={"path":"go.mod"}
[qwork:tool] end name=read id=call_1_1 ok=true took=3ms bytes=1234
[qwork:store] save session=... msgs=4
```

---

## 帶著走，是認真的：可攜式目錄設計

```text
<workdir>/                 你拷走的就是這一整包
  run.sh / run.bat        啟動器：補 PATH + 抓 python + 啟動（不 cd，cwd 就是家）
  bin/
    qwork / qwork.exe     主程式（CGO_ENABLED=0，static，好搬）
    python-dist/          第一次啟動自動下載的 standalone python（含 pip）
  qwork.toml              唯一的設定來源（不進 git，只有範例進 git）
  qwork.toml.example
  .qwork/
    sessions/             每段對話一個 .json，atomically rename 寫入
    logs/ tmp/            預留的，以後再用
```

憲法（[`docs/constitution.md`](./docs/constitution.md)）只講三件事：
**整包帶著跑、工作目錄就是家、設定產出只長在目錄裡**。
看到 `os.UserHomeDir()` 存狀態就是 bug；`-config / -root / env` 是唯一的例外，
而且必須在 `--help` 和 log 裡看得見。

買新電腦、換系統、丟隨身碟、丟雲端硬碟 — 打開就能跑。
Linux 注意 `glibc / musl` 同家族打包，Windows 注意 64/32 位元，
跨家族就到目標家族重跑一次下載。

---

## 誠實的現在式：第一版做得到 / 還沒做

做得到的，都驗過了（`go vet + go test + linux/windows cross-build + dist smoke` 全綠，CI 也一樣跑）：

```text
[x] 終端機打一句就回一句，瀏覽器開 localhost 就能多段聊
[x] echo / openai / ollama / opencode-go 四後端 + streaming 逐段吐字
[x] LLM 過載（429/502/503/504）自動 retry，不直接炸掉對話
[x] 聊天失敗時你的話還留在畫面上，不會不見
[x] sessions 存檔 + SSE + 改名/刪除 + 併發同段聊天排隊不打架
[x] 非英文介面詞已翻成英文，python UTF-8（CJK / zh-TW cp950）已修
```

還沒做的，先講清楚，不畫餅：

```text
[ ] opencode-go 目前只走 /chat/completions，qcode 那套 /responses / /messages
    分流還沒搬 — gpt-5.6-luna、qwen3.8-max 那類才有差，kimi-k3 這種完全沒差
[ ] code 高亮、server 端搜尋、多選刪除，還沒做（現在是前端過濾 + 輕量渲染）
[ ] 沒有帳號/token：localhost 預設可信，要對外開 listen 就是你明確的例外，自負風險
[ ] 沒有 compaction / sub-agent / 學習機制 — 那是 qcode 的下一批料
```

---

## 文件地圖：想挖多深，自己選

```text
README.md                你現在看的這份：產品介紹，給人看的
docs/constitution.md     憲法：整包帶著跑，位階最高，先讀它
docs/server.md           跑法、API、sessions 檔格式、可攜與安全、stderr log 格式
docs/portable-bin.md     ./bin 怎麼找 python、local pip 怎麼隔離、離線預抓怎麼做
docs/dist.md             make dist / zip 產什麼、拷走改 config 就能用的流程
Makefile                 發行線：build / vet / test / dist-linux / dist-windows / zip / clean
run.sh / run.bat         啟動器：補 PATH + 抓 python（3.12.16）+ 啟動，Linux / Windows 各一
qwork.toml.example       設定範本：openai + ollama + opencode-go 三種寫法都在裡面
```

```sh
make vet && make test && make build
./run.sh serve
# open http://127.0.0.1:7788
```

歡迎把整包拷走，改個 config，就開始用。
