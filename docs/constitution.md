# qwork 憲法

> 位階最高。所有設計、code、文件牴觸本檔時，以本檔為準。
> 要改行為前，先改這份文件。

## 第 1 條：整包目錄帶著跑（portable）

`qwork` 是一個可以整包目錄帶著跑的程式。

- 複製一個目錄，就複製了一個完整的工作環境。
- 換機器、換路徑、放 USB、丟雲端硬碟，打開就能跑。
- 不因為換了使用者、換了家目錄、換了系統而找不到設定或資料。

## 第 2 條：工作目錄 = 在哪裡執行，哪裡就是家

- 工作目錄定義為執行 `qwork` 當下的 `cwd`。
- binary 可以放在任何地方（`PATH`、`/usr/local/bin`、`./bin/qwork` 都行），
  資料跟著 `cwd` 走，不跟著 binary 位置走。
- tools 的 `read / write / shell` 預設鎖在工作目錄底下。

## 第 3 條：設定和產出只能長在工作目錄裡

所有 `qwork` 自己讀寫的東西，原則上只允許出現在兩處：

```text
<workdir>/
  qwork.toml          設定檔（唯一的設定來源）
  .qwork/             執行期產出的家（之後 sessions / logs / tmp 都在這）
    sessions/         多個聊天紀錄
    logs/             server / agent log
    tmp/              暫存、原子寫入用的暫存檔
```

禁止寫入以下地方（除非第 5 條的例外）：

- `~/.config / ~/.local/share / ~/Library / %APPDATA%`
- `/etc / /var / registry / 系統全域位置`
- 其他工作目錄以外的任意絕對路徑

看到 code 去讀 `os.UserHomeDir()` 存狀態，一律視為 bug。

## 第 4 條：config 規則

- 預設只讀 `./qwork.toml`，找不到就用內建預設值跑（目前是 `echo` stub）。
- 不做多層疊加、不讀家目錄、不讀系統全域 config。
- `-config` 可以指到別的檔案，那是使用者明確說「這次例外」，
  不是常態搜尋路徑。
- `qwork.toml` 範例永遠只放「現在需要的鍵」，
  qcode 那套 profiles / layers / thinking / redaction 不搬，除非憲法先修。

目前允許的鍵（以 `qwork.toml.example` 為準）：

```text
[server] listen
[agent]  max_steps
[provider] name / model / api_key / base_url
```

## 第 5 條：例外要明示

只有兩種例外可以跳出工作目錄：

1. 使用者用 flag / 環境變數明確指定，例如：
   `-root /tmp/ws`、`-config /somewhere/qwork.toml`、
   `OPENAI_API_KEY`、`OLLAMA_HOST` 這類 provider 原生變數。
2. 作業系統要求的暫時性東西（例如 atomic rename 的同目錄暫存檔），
   且重開後可丟棄。

例外不能變成預設搜尋路徑。寫 code 時要讓例外在 `--help` / log 看得到。

## 第 6 條：secrets 跟著目錄走，風險自負

- `qwork.toml` 裡的 `api_key` 跟著目錄一起被帶著跑。
- 所以 `qwork.toml` 預設不進 git（`.gitignore` 已擋），範例檔才進 git。
- 要分享目錄給別人前，自己先清 key 或換成 env 變數。

## 未來施工區

- `server` 啟動後，`.qwork/` 由程式第一次需要時自動 `mkdir -p`，不存在不報錯。
- 舊版曾經讀過 `~/.config/qwork/qwork.toml`，自本憲法落地起不再讀。
  搬家方式：把舊檔複製成 `./qwork.toml` 即可，不做自動遷移。
