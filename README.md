# session-dashboard

在 terminal 裡即時比較 2–3 個 Claude Code 專案的 session：token 用量，以及過程中的重大決策。

適合拿來做對照實驗，例如兩個 worktree 用不同的工作流做同一件事，即時看哪一邊花得多、各自做了哪些決定。可以直接開在 Claude Code 旁邊的 tmux 窗格裡。

## 安裝

到 GitHub Releases 下載對應平台的執行檔（macOS、Linux，arm64 和 amd64），或是：

```sh
go install github.com/osyuu/session-dashboard/cmd/session-dashboard@latest
```

## 使用

```sh
session-dashboard ~/Projects/a ~/Projects/b
```

| 參數 | 說明 |
| --- | --- |
| `PROJECT_DIR ...` | 要比較的專案目錄，最多 3 個，名稱取目錄名 |
| `--base REF` | 時間線只列出 `REF..HEAD` 的 commit，預設 `main`；專案裡沒有這個 ref 時改列最近 50 個 |

terminal 至少要 100×30，不到這個大小時只會顯示請你放大視窗。只讀不寫。

## 按鍵

| 按鍵 | 作用 |
| --- | --- |
| `m` | 切換所有面板的指標：加權、讀取快取、寫入快取、輸出、輸入 |
| `←` / `→` | 在折線圖上移動游標，圖的上框顯示各專案在那個時間點的累計值 |
| `1`–`8` | 開關時間線的事件種類：指令、你的指示、提問、回答、派工、skill、判斷、commit |
| `↑` / `↓` | 往舊的方向捲動時間線，捲到最舊的事件為止 |
| `q`、`Ctrl+C` | 離開 |

## 資料來源

- **Transcript**：`~/.claude/projects/<專案路徑把 / 和 . 換成 ->/` 底下的 `*.jsonl`，包含 `subagents/`。每 5 秒更新一次，只讀上次之後新增的部分；檔案變小或被換掉時從頭重讀。
- **Git**：各專案的 `git log` 和目前 HEAD 上的 tag。

## 畫面

四個面板同時顯示，所有數字都用目前的指標，指標名稱寫在面板的框上。

- **1 差距**：每個專案一列。總量畫成長條，用量最少的專案標為「基準」，其他專案顯示倍數和差額（例如 `×2.3 +27.4k`），再加上最近 15 分鐘每分鐘一格的 sparkline，以及最近 5 分鐘平均每分鐘用量（沒有呼叫時顯示「閒置」）。只比較一個專案時沒有基準。
- **2 累計**：累計折線圖，游標所在時間和各專案的數值寫在上框。
- **3 來源**：依專案分組，主 session 和每個 subagent 佔該專案總量的比例。
- **4 時間線**：所有專案的事件合在一起，最新的在最上面，前面標上專案名稱。包含你的指令和指示、agent 的提問和你的回答、派工（subagent、SendMessage）、skill、commit，以及「判斷」，都可以篩選。

用量用的是實際時間，所以重看已經結束的實驗時，每個專案都會顯示「閒置」。

## 限制

- **加權是估算**：輸入×1 + 寫入快取×1.25 + 讀取快取×0.1 + 輸出×5，依 Opus 公開價格比例換算，不是帳單。
- **「判斷」靠關鍵字挑段落**（跳過、改成、決定、instead、skip…），有雜訊，也會漏掉，寫在思考過程裡的推導大多抓不到。
- 同一個專案目錄底下所有的 session 都會算進去。
- 第一次載入要把現有 transcript 全部讀一遍，資料量大時（幾 GB）要等十幾秒。
- 不支援 Windows。

## 開發

```sh
go test ./...
```

`internal/collect/testdata/golden.json` 是原本 Python 版對同一組 fixture 的輸出，用來確認行為一致；重新產生的方法寫在 `internal/collect/testdata/gen_golden.py`。設計決定見 `docs/adr/`，用語見 `GLOSSARY.md`。
