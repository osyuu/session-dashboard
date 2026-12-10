# session-dashboard

即時比較 2–3 個 Claude Code 專案的 session：token 用量，以及過程中的重大決策。

適合拿來做對照實驗，例如兩個 worktree 用不同的工作流做同一件事，即時看哪一邊花得多、各自做了哪些決定。

## 使用

```sh
uv run --no-project python server.py ~/Projects/a ~/Projects/b
# 打開 http://127.0.0.1:8765
```

| 參數 | 說明 |
| --- | --- |
| `PROJECT_DIR ...` | 要比較的專案目錄，最多 3 個，名稱取目錄名 |
| `--base REF` | 時間線只列出 `REF..HEAD` 的 commit，預設 `main`；專案裡沒有這個 ref 時改列最近 50 個 |
| `--port N` | 預設 8765 |

只用 Python 標準函式庫，不需要安裝任何套件。只聽 `127.0.0.1`，只讀不寫。

## 資料來源

- **Transcript**：`~/.claude/projects/<專案路徑把 / 和 . 換成 ->/` 底下的 `*.jsonl`，包含 `subagents/`。每 5 秒重新讀一次。
- **Git**：各專案的 `git log` 和目前 HEAD 上的 tag。

## 畫面

- **數字卡**：加權總量、讀取快取、寫入快取、輸出、輸入、API 呼叫次數。
- **累計折線圖**：可以切換指標，滑鼠移上去會同時顯示各專案在那個時間點的數值。
- **依來源拆分**：主 session 和每個 subagent 各自用了多少。
- **決策時間線**：你的指令和指示、agent 的提問和你的回答、派工（subagent、SendMessage）、skill、commit，以及「判斷」，都可以篩選。

## 限制

- **加權是估算**：輸入×1 + 寫入快取×1.25 + 讀取快取×0.1 + 輸出×5，依 Opus 公開價格比例換算，不是帳單。
- **「判斷」靠關鍵字挑段落**（跳過、改成、決定、instead、skip…），有雜訊，也會漏掉，寫在思考過程裡的推導大多抓不到。
- 同一個專案目錄底下所有的 session 都會算進去。
