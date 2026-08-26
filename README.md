# Binance Trading Service

一個內部 HTTP 服務，封裝 Binance 的 wallet capital API 與現貨下單 API，讓其它服務
不必各自持有 Binance 憑證、也不必重複實作請求簽章，就能搬動加密貨幣、下市價單。

目前涵蓋四項能力：

1. **查詢入帳狀態** — Binance `GET /sapi/v1/capital/deposit/hisrec`
2. **加密貨幣出款** — Binance `POST /sapi/v1/capital/withdraw/apply`
3. **查詢出款狀態** — Binance `GET /sapi/v1/capital/withdraw/history`
4. **下市價單** — Binance `POST /api/v3/order`，並可查詢單筆訂單（`GET /v1/orders/{client_order_id}`，
   會併上即時狀態）與訂單清單（`GET /v1/orders`）

> ⚠️ **這個服務會動到真的錢，而且沒有應用層認證。** 它僅靠網路隔離保護。
> 絕對不要把它的 port 暴露到內部網路之外。詳見 [安全性](#安全性)。
>
> ⚠️ **`POST /v1/orders` 會送出真實的市價單，一旦成交無法收回。** `TRADE_SYMBOL_ALLOWLIST`
> 是本服務唯一的本地防護——它只檔得住不在允許清單內的交易對，檔不住其它輸入錯誤。

## 快速開始

```bash
cp .env.example .env
# 填入 BINANCE_API_KEY、BINANCE_API_SECRET，以及 POSTGRES_PASSWORD：
#   openssl rand -hex 32
docker compose up -d
curl -fsS localhost:8080/healthz
```

Postgres container 會在首次啟動時套用 `db/schema.sql`。

資料庫憑證一律從 `.env` 讀取（`.env` 已被 git 忽略），`docker-compose.yml` 裡沒有任何
明碼密碼。`POSTGRES_PASSWORD` **刻意不給預設值** —— 在 committed 檔案裡放一個
fallback 密碼，等於沒有把它移出版本控制。沒設就 compose 直接拒絕啟動。

app 的 `DATABASE_URL` 由 compose 用同一組 `POSTGRES_*` 變數組出來，所以兩邊不可能
不同步。因為密碼會被塞進 URL，請使用 URL-safe 的密碼（上面的 `openssl rand -hex`
產生的十六進位字串必定安全；`@ : / ? # %` 和空白會把 URL 打斷）。

## 架構

四層，依賴方向單向往下：

```
cmd/server → internal/httpapi → internal/wallet → internal/binance
              (gin handlers)     (domain service) → internal/store
```

`internal/wallet` 自己宣告它需要的介面（`internal/wallet/ports.go`），由
`internal/binance` 與 `internal/store` 去實作。因此 domain 層的測試既不需要
Binance 連線，也不需要資料庫。

`internal/trade`（現貨下單網域）與 `internal/wallet` 是同層的兩個獨立套件，結構相同、
各自宣告自己的介面（`internal/trade/ports.go`），兩者互不 import。共用的 error
sentinel（`invalid_request`、`duplicate_client_order_id`、`not_found`）放在
`internal/domainerr`，讓 `internal/httpapi` 只需要一條 `errors.Is` 鏈就能同時處理
出款與下單的錯誤。

`internal/binance` 切成 transport 層（簽章、重試、錯誤分類）以及每個 endpoint
一個小檔案。**新增一個 Binance endpoint 是「加一個檔案」，不是「改 transport 邏輯」。**

## 設定

所有設定都走環境變數，並在啟動時驗證。缺少必填值會立刻以非零狀態結束，
而不是等到第一個請求進來才失敗。

| 變數 | 預設值 | 說明 |
|---|---|---|
| `HTTP_PORT` | `8080` | 只填 port number |
| `BINANCE_API_KEY` | — | **必填** |
| `BINANCE_API_SECRET` | — | **必填** |
| `BINANCE_BASE_URL` | `https://api.binance.com` | |
| `BINANCE_RECV_WINDOW_MS` | `5000` | Binance 上限為 60000 |
| `BINANCE_TIMEOUT` | `15s` | 單次請求逾時 |
| `BINANCE_TIME_SYNC` | `true` | 啟動時探測 Binance 伺服器時間 |
| `DATABASE_URL` | — | **必填** |
| `LOG_LEVEL` | `info` | `debug`、`info`、`warn`、`error` |
| `SHUTDOWN_TIMEOUT` | `10s` | 關閉時排空請求的寬限時間 |
| `TRADE_SYMBOL_ALLOWLIST` | — | **必填**。逗號分隔的交易對清單，例如 `BTCUSDT,ETHUSDT`（會自動轉大寫、去重）。沒設定服務就無法啟動——市價單一旦成交無法收回，遺漏這個變數不能靜默等於「任何交易對都可以」 |

API key、secret 與 database URL 永遠不會被記錄到日誌：`config.Config.String()`
一律將它們遮蔽。

## API

時間在輸入與輸出兩個方向都是 **RFC3339 UTC**。金額在兩個方向都是
**decimal 字串** —— 絕不使用 JSON number，因為 float 無法精確表示加密貨幣金額。

| Method | Path | 用途 |
|---|---|---|
| `POST` | `/v1/withdrawals` | 發起出款 |
| `GET` | `/v1/withdrawals` | 出款清單（交易所視角） |
| `GET` | `/v1/withdrawals/{binance_id}` | 依 Binance 的 id 查單筆出款 |
| `GET` | `/v1/withdrawal-requests` | 我方送出紀錄的清單 |
| `GET` | `/v1/withdrawal-requests/{client_order_id}` | 單筆我方紀錄，併上即時狀態 |
| `GET` | `/v1/deposits` | 入帳清單 |
| `POST` | `/v1/orders` | 下市價單 |
| `GET` | `/v1/orders` | 訂單清單（我方紀錄，不即時查 Binance） |
| `GET` | `/v1/orders/{client_order_id}` | 依我方 `client_order_id` 查詢單筆訂單，併上即時狀態 |
| `GET` | `/healthz` | Liveness（完全不碰資料庫） |
| `GET` | `/readyz` | Readiness（會 ping 資料庫） |

### 為什麼讀取分成兩組資源

出款送出逾時的時候，我們拿不到 Binance 的出款 id —— 只有我方的
`client_order_id` 存在。這種紀錄從交易所視角完全看不到，但它恰恰是最需要被檢查的
那一筆。這兩組資源也無法合併成同一個路徑，因為兩種 id 都是 32 字元的十六進位字串，
無法區分。

### 發起出款

```bash
curl -fsS -X POST localhost:8080/v1/withdrawals \
  -H 'Content-Type: application/json' \
  -d '{
    "coin": "USDT",
    "network": "ETH",
    "address": "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
    "amount": "8.91"
  }'
```

`network` 是**必填**，即使 Binance 把它視為選填。對一個會動到錢的操作來說，
讓 Binance 自行挑選預設鏈是危險的隱性行為。

`client_order_id` 是選填。沒給的話服務會自動產生一個。**如果你要 idempotency，
就要自己帶。** 沒帶而重試會產生第二筆獨立的出款，所以重複防護的責任在呼叫方。

其它選填欄位：`address_tag`、`client_order_id`、`name`、`wallet_type`（0 為 spot、
1 為 funding）、`transaction_fee_flag`。

> 未知的 JSON 欄位會被**拒絕**並回傳 `400`。把 `address_tag` 打成 `addressTag`
> 不會被靜默忽略 —— 在 XRP、XLM、EOS 這類鏈上，少了 destination tag 的出款通常
> 拿不回來。

### 查詢出款

```bash
# 交易所視角，帶篩選條件
curl -fsS 'localhost:8080/v1/withdrawals?coin=USDT&status=completed&limit=20'

# 依 Binance 的出款 id 查詢
curl -fsS localhost:8080/v1/withdrawals/b6ae22b3aa844210a7041aee7589627c

# 我方送出紀錄；這是對帳用的查詢
curl -fsS 'localhost:8080/v1/withdrawal-requests?submit_state=pending'

# 單筆我方紀錄，併上 Binance 的即時狀態
curl -fsS localhost:8080/v1/withdrawal-requests/3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d
```

### 查詢入帳

```bash
curl -fsS 'localhost:8080/v1/deposits?coin=USDT&status=success&limit=20'
```

### 下單

```bash
curl -fsS -X POST localhost:8080/v1/orders \
  -H 'Content-Type: application/json' \
  -d '{
    "symbol": "BTCUSDT",
    "side": "BUY",
    "type": "MARKET",
    "quote_order_qty": "100"
  }'
```

回應（`201`）：

```json
{
  "client_order_id": "9f2c1a3b4c5d6e7f8091a2b3c4d5e6f7",
  "binance_order_id": 28,
  "submit_state": "submitted",

  "symbol": "BTCUSDT",
  "side": "BUY",
  "type": "MARKET",
  "quantity": null,
  "quote_order_qty": "100",
  "price": null,
  "time_in_force": null,

  "status": "filled",
  "status_raw": "FILLED",
  "status_source": "snapshot",
  "executed_qty": "0.00231000",
  "cumulative_quote_qty": "99.98",
  "average_price": "43281.38",
  "fills": [
    { "price": "43281.38", "qty": "0.00231000",
      "commission": "0.00009990", "commission_asset": "BNB", "trade_id": 56 }
  ],

  "transact_time": "2026-08-25T04:15:22Z",
  "created_at": "2026-08-25T04:15:22Z",
  "info": null
}
```

`symbol` 必須出現在 `TRADE_SYMBOL_ALLOWLIST` 裡（會先轉大寫再比對），否則 `400`。
`side` 是 `BUY` 或 `SELL`；`type` 目前只接受 `MARKET`。`quantity`（基礎資產數量）與
`quote_order_qty`（計價資產數量）**必須恰好給一個**——兩個都給或都不給都是 `400`。

`price` 與 `time_in_force` 這兩個欄位存在於請求格式裡，但市價單一旦帶了就會被拒絕，
訊息是「not accepted for a MARKET order」而不是「未知欄位」——這樣將來開放限價單時，
呼叫方的請求格式不必變，只需要放寬驗證邏輯。

`client_order_id` 選填，不給的話服務會自動產生一個。**`newClientOrderId` 不是
idempotency key**：Binance 只在前一筆訂單還處於「open」狀態時才會擋掉重複的 id，
而市價單一旦成交就不再是 open，所以逾時後直接重試會下出第二筆獨立的訂單。真正防止
重複下單的是資料庫裡 `client_order_id` 的 unique 約束，不是這個參數。

`status`、`status_raw`、`status_source` 三者永遠同時是 `null` 或同時有值：`status`
是 domain 字串（小寫），`status_raw` 保留 Binance 的原始字串（即使 `status` 是
`unknown` 也一樣），`status_source` 是 `snapshot`（下單當下的快照）或 `live`
（剛查詢過 Binance）。`average_price` 是 `cumulative_quote_qty / executed_qty`
算出來的，沒有任何成交時是 `null`，而不是 `0`。

### 查詢訂單

```bash
# 單筆，我方紀錄併上 Binance 的即時狀態
curl -fsS localhost:8080/v1/orders/9f2c1a3b4c5d6e7f8091a2b3c4d5e6f7

# 清單，只讀我方紀錄，不會即時查詢 Binance
curl -fsS 'localhost:8080/v1/orders?symbol=BTCUSDT&status=filled&limit=20'
```

`GET /v1/orders/{client_order_id}` 用我方的 `client_order_id`（而非 Binance 的
`binance_order_id`）當 path key，因為它是唯一保證存在的 handle——包括送出結果未知
（`submit_state: pending`）的那一列。查到紀錄後，會用該紀錄的 `symbol` 去問 Binance
的即時狀態並覆蓋回應；即時查詢失敗時原樣回傳我方的紀錄，不會讓這個附加行為擋住主要結果。

`GET /v1/orders` 只讀我方的資料庫，**不會**呼叫 Binance——N 筆紀錄會變成 N 次 Binance
呼叫，划不來。也因為 `GET /api/v3/order` 與 `GET /api/v3/allOrders` 都要求帶
`symbol`，Binance 沒辦法回答「這個服務今天下了哪些單」，所以訂單**沒有**像出款那樣
的交易所視角清單。**不透過這個服務下的單，在這裡完全看不到**——這是刻意接受的限制。

### 查詢參數

`GET /v1/withdrawals`：`coin`、`status`、`client_order_id`、`start_time`、
`end_time`、`offset`、`limit`

`GET /v1/withdrawal-requests`：`coin`、`submit_state`、`start_time`、`end_time`、
`offset`、`limit`

`GET /v1/deposits`：`coin`、`status`、`tx_id`、`start_time`、`end_time`、`offset`、
`limit`、`include_source`

`GET /v1/orders`：`symbol`、`side`、`type`、`status`、`submit_state`、
`binance_order_id`、`start_time`、`end_time`、`offset`、`limit`

驗證在這一層就做掉，不會拖到 Binance 才報錯：

- 區間超過 **90 天** → `400`
- 有帶 `client_order_id` 時區間超過 **7 天** → `400`（這是 Binance 自己更嚴的限制）
- `limit` 超過 **1000** → `400`
- `start_time` / `end_time` 只給其中一個 → `400`，因為半指定的區間會與 Binance
  的預設值靜默組合，產生呼叫方沒預期的範圍
- `offset` 預設 `0`；`limit` 預設 **100**，刻意低於 Binance 的 1000，
  這樣忘記分頁的呼叫方不會一次拉一千筆

`GET /v1/orders` 套用同樣的 90 天區間上限、`start_time`/`end_time` 需成對給、
`offset`/`limit` 規則；`client_order_id` 的 7 天限制是 Binance 出款歷史特有的規則，
訂單清單沒有這條。

### 狀態值

`status` 在請求與回應中都是 domain 字串 —— 絕不是 Binance 的整數。
原始整數仍會以 `status_code` 回傳。

**出款：** `email_sent` (0)、`cancelled` (1)、`awaiting_approval` (2)、
`rejected` (3)、`processing` (4)、`failure` (5)、`completed` (6)

**入帳：** `pending` (0)、`success` (1)、`rejected` (2)、
`credited_cannot_withdraw` (6)、`wrong_deposit` (7)、`awaiting_user_confirm` (8)

Binance 並未把所有出款狀態碼都寫進文件。未知的代碼會以 `"unknown"` 回傳，
原始整數保留在 `status_code` 裡；它永遠不會導致請求失敗。

**訂單：**訂單的 `status` 對應的是 Binance 的字串狀態，不是整數，所以原始值放在
`status_raw`（保留大寫）而不是 `status_code`：

`new` (`NEW`)、`pending_new` (`PENDING_NEW`)、`partially_filled` (`PARTIALLY_FILLED`)、
`filled` (`FILLED`)、`canceled` (`CANCELED`)、`pending_cancel` (`PENDING_CANCEL`)、
`rejected` (`REJECTED`)、`expired` (`EXPIRED`)、`expired_in_match` (`EXPIRED_IN_MATCH`)

同樣地，Binance 沒有承諾這份狀態清單是封閉的：未知的字串會以 `"unknown"` 回傳，
`status_raw` 保留原始字串，永遠不會導致請求失敗。

資料庫裡的 `orders.order_status` 欄位下單之後**不會**再被更新，它只是下單當下的
快照（對應 `status_source: "snapshot"`）。市價單一旦被接受就是終態，所以這個快照
通常就是最終真相；要拿到 Binance 目前的即時狀態，走 `GET /v1/orders/{client_order_id}`
（對應 `status_source: "live"`）。

### `submit_state` 與 `status` 的差別

`submit_state` 是**我方的**，它只回答一個問題：我們的請求有沒有送達 Binance？

| `submit_state` | 意義 |
|---|---|
| `pending` | 呼叫前就寫入。**結果未知** —— 這個呼叫可能送到了，也可能沒有。 |
| `submitted` | Binance 接受了請求並回傳 id。 |
| `failed` | Binance 回應並拒絕。`info` 帶著它的訊息。 |

`status` 是 **Binance 的**出款狀態，一律即時查詢。只要沒有 Binance id 可查，
它就是 `null` —— 而 `pending` 的紀錄正是這種情況。

訂單不太一樣：`status` 預設是下單當下的快照（`status_source: "snapshot"`），只有
`GET /v1/orders/{client_order_id}` 才會即時覆蓋成 `live`；`GET /v1/orders` 清單
一律回傳快照，不即時查詢。兩邊都一樣的是——`status`、`status_raw`、`status_source`
沒有值時全部是 `null`，`submit_state: pending` 的紀錄正是這種情況。

### 錯誤

所有失敗（包含 `404` 與 `405`）都使用同一種格式：

```json
{"error": {"code": "upstream_rejected", "message": "Insufficient balance.", "binance_code": -4026}}
```

| HTTP | `code` | 情境 |
|---|---|---|
| 400 | `invalid_request` | 參數驗證失敗 |
| 404 | `not_found` | 查無此紀錄或此路由 |
| 405 | `method_not_allowed` | 該路徑不接受此 method |
| 409 | `duplicate_client_order_id` | 這個 `client_order_id` 先前已送出過 |
| 422 | `upstream_rejected` | Binance 基於業務原因拒絕 |
| 429 | `rate_limited` | Binance 流量限制；`Retry-After` 會被轉傳 |
| 502 | `upstream_error` | Binance 5xx，或**我方**的 API key／權限問題 |
| 504 | `upstream_timeout` | 逾時 —— **出款或下單結果未知** |
| 500 | `submitted_but_unrecorded` | Binance 已接受出款，但我方寫入失敗 —— **錢已經動了** |
| 500 | `order_placed_but_unrecorded` | Binance 已接受訂單，但我方寫入失敗 —— **單已經下了** |
| 500 | `internal_error` | 本服務自身的錯誤；細節只寫入日誌，不會回傳 |

Binance 的認證失敗會被轉成 `502` 而非 `401`：API key 設定錯誤是維運問題，
不是呼叫方的錯。

#### `POST /v1/withdrawals` 失敗時的對帳欄位

送出失敗時，`error` 裡會帶上所有能用來對帳的線索：

- `client_order_id` 在送出呼叫本身的每一種失敗上都會出現
  （`upstream_timeout`、`upstream_rejected`、`rate_limited`、`upstream_error`、
  `submitted_but_unrecorded`）。**即使 id 是服務自動產生的也會回傳** —— 而這正是
  常見情況，否則那個 id 就再也找不回來了。
- `binance_withdraw_id` 只在 `submitted_but_unrecorded` 時出現：Binance 已經用這個
  id 回應，之後我方的記帳寫入才失敗。

```json
{"error": {
  "code": "submitted_but_unrecorded",
  "message": "the withdrawal was submitted to binance as b6ae22b3aa844210a7041aee7589627c but recording it failed; reconcile using client_order_id 3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d",
  "client_order_id": "3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d",
  "binance_withdraw_id": "b6ae22b3aa844210a7041aee7589627c"
}}
```

#### `POST /v1/orders` 失敗時的對帳欄位

下單失敗時，`error` 裡同樣會帶上對帳所需的線索：

- `client_order_id` 在下單呼叫本身的每一種失敗上都會出現。
- `binance_order_id` 只在 `order_placed_but_unrecorded` 時出現：Binance 已經接受
  這筆訂單，之後我方的記帳寫入才失敗。

```json
{"error": {
  "code": "order_placed_but_unrecorded",
  "message": "the order was placed on binance as 28 but recording it failed; reconcile using client_order_id 9f2c1a3b4c5d6e7f8091a2b3c4d5e6f7",
  "client_order_id": "9f2c1a3b4c5d6e7f8091a2b3c4d5e6f7",
  "binance_order_id": 28
}}
```

#### `409 duplicate_client_order_id` 會回傳原始紀錄

回應內容還會帶一個頂層欄位，裝著第一次送出時的紀錄，這樣為了 idempotency 而重試的
呼叫方不必再發第二個請求就能知道當初的結果：出款是 `withdrawal`，下單是 `order`：

```json
{
  "error": {"code": "duplicate_client_order_id", "message": "duplicate client order id: 3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d"},
  "withdrawal": {"client_order_id": "3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d", "submit_state": "submitted", "...": "..."}
}
```

```json
{
  "error": {"code": "duplicate_client_order_id", "message": "duplicate client order id: 9f2c1a3b4c5d6e7f8091a2b3c4d5e6f7"},
  "order": {"client_order_id": "9f2c1a3b4c5d6e7f8091a2b3c4d5e6f7", "submit_state": "submitted", "...": "..."}
}
```

如果原始紀錄取不到，`withdrawal` 或 `order` 欄位會被省略；`409` 仍然照常回傳，
不會被這個次要失敗掩蓋掉。

## 出款逾時後的復原程序

這正是這個資料庫存在的理由。

`POST /v1/withdrawals` 回傳 `504 upstream_timeout` 代表**我們不知道**這筆出款
到底有沒有送出去。回應裡會帶著 `client_order_id`。要查出實際發生了什麼：

```bash
curl -fsS 'localhost:8080/v1/withdrawals?client_order_id=<the-id>&limit=10'
```

這會用 Binance 的 `withdrawOrderId` 去查（7 天內有效）。查得到紀錄代表送出去了，
查不到代表沒有。

要找出所有處於未知狀態的送出紀錄：

```bash
curl -fsS 'localhost:8080/v1/withdrawal-requests?submit_state=pending'
```

**不要直接重試逾時的出款。** 逾時無法與「已送達」區分，重試等於冒著出款兩次的風險。
先確認結果再說。

## 下單逾時後的復原程序

`POST /v1/orders` 回傳 `504 upstream_timeout` 代表**我們不知道**這筆訂單到底有沒有
送出去。`newClientOrderId` 在這裡幫不上忙：Binance 只在前一筆訂單還處於「open」狀態
時才會擋掉重複的 id，而市價單一旦成交就不再是 open，所以直接重試會下出第二筆獨立的
訂單。回應裡會帶著 `client_order_id`。要查出實際發生了什麼：

```bash
curl -fsS localhost:8080/v1/orders/<the-id>
```

這會用該紀錄的 `symbol` 去查 Binance 的即時狀態並覆蓋回應。查得到即時狀態代表訂單
確實送達了 Binance；`status` 仍是 `null` 則代表這次查詢也沒能確認結果，需要另外用
Binance 後台或 `GET /api/v3/order` 交叉確認。

要找出所有處於未知狀態的訂單：

```bash
curl -fsS 'localhost:8080/v1/orders?submit_state=pending'
```

**不要直接重試逾時的下單請求。** 逾時無法與「已送達」區分，重試等於冒著下兩張單的
風險。先確認結果再說。

## 資料庫

兩張表：`withdrawals` 存放我方的出款送出紀錄，`orders` 存放我方的下單送出紀錄與
下單當下的執行快照。入帳沒有建表：入帳是外部發生的事件，我們沒有自己的 id 可以
對照，所以入帳狀態一律即時查詢。

`db/schema.sql` 是 schema 的**唯一來源**。沒有 migration。這個檔案是 idempotent 的，
可以重複套用：

```bash
make db-apply DATABASE_URL='postgres://...'
```

docker-compose 掛載到 `/docker-entrypoint-initdb.d/` 的部分，只會在 volume 為空的
首次啟動時執行。

**要知道的取捨：** 沒有 migration 就代表破壞性變更 —— 改欄位型別、刪除或重新命名
欄位 —— 都不會被處理，必須對既有資料庫人工介入。

## 測試

```bash
make test               # 單元測試；不需憑證、不需資料庫，隨時都該跑
make test-integration   # 需要 TEST_DATABASE_URL
make test-testnet       # ⚠️ 在 Binance 現貨 testnet 下真實訂單（虛擬資金）；需要
                         #    BINANCE_TESTNET_API_KEY 與 BINANCE_TESTNET_API_SECRET
make test-live          # ⚠️ 會呼叫真實的 Binance API；需要憑證
make test-all           # 以上四者
make lint               # go vet
```

`go test ./...` 在沒有憑證、沒有資料庫的情況下也會通過。任何需要外部資源的測試都
放在 build tag（`live`、`integration`）之後，缺少對應環境變數時會自動 skip。

### 整合測試

```bash
docker compose up -d db

# 從 .env 取出同一組憑證，不要另外寫死一份
set -a; . ./.env; set +a
export TEST_DATABASE_URL="postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@localhost:5432/${POSTGRES_DB}?sslmode=disable"

make test-integration
```

這些測試跑在真實的 Postgres 上，因為被測試的行為*本身就是*資料庫的行為：
unique 約束、partial unique index，以及 `NUMERIC(38,18)` 的精度。

### Testnet 測試

```bash
export BINANCE_TESTNET_API_KEY=...
export BINANCE_TESTNET_API_SECRET=...
make test-testnet
```

出款沒有沙盒環境（見下一節），但現貨下單有：Binance 的 spot testnet 用虛擬資金，
無法轉入或轉出真錢。這些測試會在 testnet 上真的下市價單並查詢結果，用來驗證簽章、
參數編碼與回應解析對真正的 Binance 伺服器是否有效。

`BINANCE_TESTNET_API_KEY` 與 `BINANCE_TESTNET_API_SECRET` 是刻意跟正式環境的
`BINANCE_API_KEY`／`BINANCE_API_SECRET` 分開的一組憑證，測試本身也會在送出任何請求
前，先斷言 base URL 含有 `testnet` 字樣，避免這份測試不小心打到正式 API。

### Live 測試

⚠️ **執行 `make test-live` 之前請先讀這段。**

`make test-live` 只涵蓋 wallet capital 這些 endpoint（入帳、出款）；現貨下單的
Binance API 整合驗證走的是上面的 `make test-testnet`，兩者不重疊。

Binance 的 spot testnet **不提供** `/sapi/*` 這些 endpoint。出款沒有沙盒環境 ——
一個有效的出款請求就是真的在動錢。

因此 live 測試被刻意設計成**沒有任何一個會動到資金**：

- 入帳歷史與出款歷史是真的去呼叫，這是安全的
- 出款 endpoint 是用一個**不可能存在的 coin** 去呼叫，讓 Binance 在參數驗證階段就
  拒絕。測試斷言的是*回來的是哪一種*錯誤：拿到參數層級的拒絕，就證明簽章、路由與
  金鑰權限三者都正常；拿到認證錯誤（-1022、-2014、-2015）則代表整合真的壞了。

**絕對不要把 `internal/binance/live_test.go` 改成可能成功的出款請求。**

如果 live 出款測試在認證碼的斷言上失敗，代表 API key 沒有開啟提款權限，或呼叫端
IP 不在白名單內。那是關於部署的真實發現，不是測試壞了。

## 安全性

- **沒有應用層認證。** 任何能連到這個 port 的人都能發起出款或下單。部署時必須確保
  網路隔離。`internal/httpapi/router.go` 裡的 middleware chain 就是將來要插入 API
  key 或 mTLS 的位置。
- 憑證永遠不會被記錄。內部錯誤的細節會寫入日誌但絕不回傳，所以連線字串不可能洩漏
  到回應裡。
- GET 的簽章是走 query string 的（`internal/binance/signer.go`），這代表 Go 的
  `net/http` 拋出的原始傳輸錯誤本身可能帶著完整的簽章 URL。`respondError` 不會把
  那段原始文字回傳出去：網路失敗（`upstream_timeout`）一律換成固定訊息，其它
  upstream 訊息則會被防禦性地截斷。
- POST 的參數走 form body 而非 query string，所以出款的目標地址與金額不會出現在
  任何 proxy 或 web server 的 access log 裡。
- 出款的完整參數（coin、network、amount、address 等）會記錄在
  `withdrawals.request_payload` 這個資料庫欄位供審計，但刻意**不**寫入應用程式的
  結構化日誌 —— 詳見 `internal/httpapi/middleware.go` 裡 `loggingMiddleware` 的註解。
  審計軌跡是資料庫，日誌不該是它的第二份副本。
- 訂單的 `symbol`、`side`、`quantity`／`quote_order_qty` **會**出現在應用程式日誌裡
  （`internal/trade` 用結構化欄位記錄）。這跟出款不同——它們不是機密資料，而是排查
  交易事故時必要的資訊。`loggingMiddleware` 仍然不記錄任何 request body，出款那條
  路徑沒有改變。

## 維運須知

- **時鐘偏移。** Binance 會拒絕 timestamp 落在 `recvWindow` 之外的簽章請求
  （錯誤碼 -1021）。Client 會在啟動時探測一次 Binance 的伺服器時間並套用偏移量。
  若同步失敗，服務會記一筆警告並繼續啟動。持續出現 -1021 代表主機時鐘在啟動之後
  漂移了 —— 重啟 container 或修正 NTP。
- **流量限制。** 目前沒有主動的 client 端限流器。相關的權重（出款 UID 900、
  歷史查詢 UID 18000）遠高於預期流量。Binance 的 429（流量限制）與 418（IP ban）
  在 `internal/binance/errors.go` 裡被歸為同一個 `ErrKindRateLimit`，對外都呈現為
  `429 rate_limited`，並在 Binance 有給的時候轉傳 `Retry-After` —— 本服務目前
  **不會**區分 ban 與一般流量限制。如果你看到持續的 `429 rate_limited`，
  請查上游日誌或直接打一次 Binance，確認真實狀態是不是 418。
  Token bucket 以及把 418 獨立呈現，都是有記錄在案的未來擴充點。
  遇到 418 時 client 不會重試，避免延長既有的封鎖。
- **重試。** 讀取類 endpoint 遇到暫時性失敗會以指數退避重試。
  **出款與下單 endpoint 永遠不重試** —— 因為逾時無法與「已送達」區分，重試就是
  重複出款或重複下單。下單還多一個理由：`newClientOrderId` 只在前一筆訂單還處於
  open 狀態時才擋得住重複 id，而市價單永遠不會停在 open 狀態。

## 已知的擴充點

- `internal/binance/client.go` 裡的 client 端限流器
- 多帳戶支援：`account_id` 欄位與憑證的介面接縫都已預留，所以 schema 與 domain
  介面都不需要改動
- 背景狀態輪詢，如果將來有呼叫方需要 push 式更新而不是主動來查
- API key 或 mTLS 認證 middleware
- 限價單（`LIMIT`）：`OrderType`、`orders.order_type` 欄位與 `internal/trade/validate.go`
  裡的 switch 分支都已預留，開放限價單只需要在該 switch 裡新增一個驗證分支
