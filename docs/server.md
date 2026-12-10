# Web 與 Server

> 位階：憲法之下。憲法說整包帶著跑、資料跟著 `cwd` 走，
> 這份規定 server 怎麼跑、web 長什麼樣、sessions 存哪裡。

## 一句話

```sh
./run.sh serve
# open http://127.0.0.1:7788
```

`qwork` 單一 binary = http server + agent loop + tools + provider。
瀏覽器只是 localhost 上的 thin client，所有運算都在本機。

## 跑起來

```sh
# 開發（repo 根）
make build
cp qwork.toml.example qwork.toml   # 沒這個檔就用 echo stub 跑
./run.sh serve                       # = ./bin/qwork serve，讀 ./qwork.toml
./run.sh serve -listen 127.0.0.1:8899
./run.sh -provider ollama -model llama3.1 serve

# CLI 單發還在（有 prompt 就是 CLI，沒 prompt 在終端機就是 serve）
./run.sh "hello qwork"
echo "hi" | ./run.sh

# 發行包（拷走改 config 就能用）
make dist
cp -r dist/qwork-linux-amd64 /tmp/demo-work
cd /tmp/demo-work
vim qwork.toml
./run.sh serve
```

啟動會印版本、監聽位址、workdir、provider/model，方便確認例外（憲法第 5 條）：

```text
qwork v0.3.0 serving on http://127.0.0.1:7788  (workdir=. provider=openai model=gpt-5-mini)
open http://127.0.0.1:7788 in your browser (localhost only)
```

啟動時自動 `mkdir -p ./.qwork/sessions/`，空目錄也能開 web 看到空列表。

## Web 介面（先參考 ChatGPT）

```text
+--------+----------------------------------+
| ＋新對話 |  當前對話標題              ...   |
+--------+----------------------------------+
| 搜尋   |                                  |
|-------- |  you: 幫我看一下這個 repo      |
| 對話 1 |                                  |
| 對話 2 |  assistant: 好，這是結構 ...     |
| 對話 3 |  [tool: read go.mod]             |
| ...    |                                  |
|        |  > 輸入框 ................ [送出] |
+--------+----------------------------------+
```

- 左：新對話 + 搜尋 + 列表（按更新時間倒序）+ 後端資訊（provider/model）。
- 右：標題 + 改名/刪除 + 訊息串 + 輸入框。
- `Enter` 送出，`Shift+Enter` 換行。
- 串流：送出後先看到 `echo`-like deltas 即時長出來，tool 呼叫會插一句
  `呼叫工具：read …`，跑完一次重繪完整 transcript。
- 渲染：純前端 `renderLite`（``` 區塊 + `inline` + 換行），無 CDN，斷網可用。
- tool 結果收在黃色虛線框，`[tool: name · id]` + 結果字數，預設展開。

之後再加：刪除確認已有，改名/搜尋已有；code block 高亮、搜尋後端化、
多選刪除還沒做。

## HTTP API（同源，無 auth，預設只聽 localhost）

| 方法 | 路徑 | 說明 |
|------|------|------|
| GET | `/` | web UI（embed） |
| GET | `/app.js` `/style.css` | 靜態（embed，`no-store`） |
| GET | `/api/health` | `{ok, version, provider, model, time}` |
| GET | `/api/config` | `{listen, max_steps, provider, model}`（不含 `api_key`） |
| GET | `/api/sessions` | 列表（newest-first summaries） |
| POST | `/api/sessions` | `{title?}` → 建新對話 |
| GET | `/api/sessions/{id}` | 全量（含 `messages`） |
| DELETE | `/api/sessions/{id}` | 刪除（不存在 → 404） |
| POST | `/api/sessions/{id}/rename` | `{title}` → 改名 |
| POST | `/api/sessions/{id}/chat` | `{prompt}` → 跑 agent（見下） |

`{id}` 只允許 `[A-Za-z0-9_-]`（`..`、斜線一律 400/404），對應檔名。

### `/chat` 兩種回法

- `Accept: application/json`（或 `?stream=0`）：跑完一次回全量 session JSON。
- `Accept: text/event-stream`（web 預設）：SSE：

```text
event: delta      {"delta":"..."}        # provider streaming 文字
event: tool_start {"name":"read","id":"...","args":"..."}
event: tool_end   {"name":"read","id":"...","ok":true}
event: done       {id,title,messages:[...]}  # 完整 transcript
event: error      {"error":"..."}        # 跑失敗（headers 已送 200，只能用事件報錯）
```

同一個 session 的併發 chat 用 mutex 序列化，避免 history 交錯。

## Sessions 檔案格式

```text
<workdir>/.qwork/sessions/<id>.json
```

```json
{
  "id": "20261210-055443-ddc9ad8db0b3",
  "title": "hello web",
  "created_at": "2026-12-10T05:54:43Z",
  "updated_at": "2026-12-10T05:54:46Z",
  "messages": [
    {"role": "user", "content": "hello web"},
    {"role": "assistant", "content": "echo: hello web"},
    {"role": "assistant", "tool_calls": [{"id": "call_1_1", "name": "read", "arguments": {"path": "go.mod"}}]},
    {"role": "tool", "name": "read", "tool_call_id": "call_1_1", "content": "..."}
  ]
}
```

- `id` = `YYYYMMDD-HHMMSS-` + 6 bytes hex（filesystem-safe）。
- `title` 首輪自動取 `DefaultTitle(prompt)`（單行化、24 字截斷 + `…`）。
- `messages` 就是 `llm.Message` 陣列：`system` 不存（server 重播時 agent 會補）。
- 寫入是同目錄 `*.tmp` + `rename`（atomic，不用系統暫存，合憲法第 5 條）。
- `GET /api/sessions` 只回 `Summary{id,title,created_at,updated_at,message_count}`。

## 可攜與安全

- 設定只讀 `./qwork.toml`（或明確 `-config`），sessions 只寫 `./.qwork/`。
- 不讀寫家目錄、`XDG_*`、`%APPDATA%`。看到 `UserHomeDir` 存狀態一律 bug。
- `api_key` 跟著目錄走（憲法第 6 條）：`qwork.toml` 不進 git，分享前自己清 key。
  `/api/config` 永遠不回 key。
- 預設只聽 `127.0.0.1`。要對外開是你的明確例外（改 `listen`），風險自負。
- 同源無 auth：localhost 預設可信，之後要加 token 再修憲法。

## 限制（誠實版）

- provider 回什麼才 stream 什麼：`echo` 是一次回、`openai/ollama` 也都是
  non-stream（`stream:false`）→ 你看到的 progressive 是「整段一次來」，
  不是 token 級。真 streaming 要等 provider 端補 `stream:true`。
- 同 session 併發 chat 會排隊（mutex），不會 500，但第二個要等第一個跑完。
- 檔名即 id：不要手動改檔名，改壞 `List()` 會直接跳過。
