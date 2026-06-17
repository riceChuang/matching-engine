# 撮合系統(Matching Engine)設計文件

- 日期:2026-06-17
- 狀態:已確認,待轉為實作計畫
- 目標:在 local 環境模擬一個股票撮合系統,後端 Go、前端原生網頁,聚焦「學會撮合系統」。

## 1. 目標與範圍

打造一個可在本機 `go run .` 一鍵啟動的股票撮合模擬器:

- 機器人造市者維持流動性(B 模式:機器人陪跑 + 使用者親自下單)。
- 單一股票標的,單一 order book。
- 支援限價單(Limit)與市價單(Market)。
- 純記憶體運算,重啟即得乾淨市場,零外部依賴。
- 行情走 WebSocket 主動推送,下單走 HTTP POST。
- 前端原生 HTML/JS + `lightweight-charts`,顯示 K 線圖(1s / 1m 可切換)、買賣盤、下單面板。
- 撮合引擎採單一 goroutine + channel(actor 模型),零鎖、天然序列化。

### 明確不做(YAGNI)

- 不做多檔股票(架構上日後改成 `map[symbol]*OrderBook` 即可)。
- 不做 IOC / FOK 等進階訂單。
- 不做持倉 / 損益 / 帳戶帳務(撮合之上的獨立系統)。
- 不做持久化(SQLite 等),純記憶體。
- 不做高吞吐無鎖架構(LMAX Disruptor 等),local 模擬用不到。

## 2. 整體架構與資料流

```
┌─────────────────────────────────────────────────────────────┐
│                         瀏覽器 (localhost)                      │
│  ┌────────────┐  ┌──────────────┐  ┌────────────────────┐    │
│  │  K 線圖     │  │  買賣盤        │  │  下單面板           │    │
│  │ (1s / 1m)  │  │ (order book)  │  │ (限價/市價,買/賣)  │    │
│  └─────▲──────┘  └──────▲───────┘  └─────────┬──────────┘    │
│        │                │                     │               │
│        │  WebSocket     │                     │  HTTP POST    │
│        │  (行情推送)     │                     │  (下單)        │
└────────┼────────────────┼─────────────────────┼──────────────┘
         │                │                     │
┌────────┼────────────────┼─────────────────────┼──────────────┐
│        │   Go Server (單一程式, go run 一鍵啟動)               │
│  ┌─────┴────────────────┴─────┐         ┌──────▼──────────┐   │
│  │   WebSocket Hub (廣播)      │         │  HTTP Handler   │   │
│  │   - 管理所有連線            │         │  - 收下單請求    │   │
│  │   - 推送行情/成交/K線        │         │  - 轉成 message  │   │
│  └─────▲──────────────────────┘         └──────┬──────────┘   │
│        │ events                                 │ orders       │
│        │                  ┌─────────────────────▼──────────┐  │
│        │                  │       撮合引擎 (單一 goroutine)   │  │
│        │   ┌──────────────┤  - 從 channel 取單,逐筆撮合       │  │
│        └───┤  event bus   │  - 維護 order book               │  │
│            │              │  - 價格優先 / 時間優先            │  │
│            └──────────────┤  - 產生成交 → 更新 K 線聚合器     │  │
│                           └──────────▲───────────────────────┘  │
│                                      │ orders                    │
│            ┌─────────────────────────┴──────────┐               │
│            │   機器人造市者 (goroutine)            │               │
│            │  - 公允價隨機漫步                     │               │
│            │  - 雙側持續掛單 (bid/ask spread)     │               │
│            └────────────────────────────────────┘               │
└──────────────────────────────────────────────────────────────┘
```

### 訂單生命週期(資料流)

1. **訂單來源**:使用者前端按買/賣 → HTTP POST `/api/order`;機器人 goroutine 定時產生掛單。兩者轉成同一種 `Order` message。
2. **進入引擎**:所有 order message 丟進撮合引擎的單一 channel,引擎 goroutine 一次處理一筆(天然序列化、無鎖)。
3. **撮合**:引擎依「價格優先、時間優先」嘗試撮合。能成交產生 `Trade` 並吃掉對手單;限價單剩餘量掛簿等待。
4. **產生事件**:撮合後發出事件——成交(trade)、order book 變動(book update)、新成交價餵給 K 線聚合器。
5. **K 線聚合**:聚合器把成交價歸進對應秒/分 K 棒(OHLCV)。
6. **推送前端**:WebSocket Hub 把事件廣播給所有連線瀏覽器,前端即時更新。

### 核心併發原則

所有會改動 order book 的操作,**只有撮合引擎那一個 goroutine 能做**。其他角色(HTTP handler、機器人)只能送 message,不能直接碰 order book。這是零鎖序列化的核心。

## 3. 下單到內部處理的循序圖(Sequence Diagram)

```mermaid
sequenceDiagram
    autonumber
    participant U as 使用者瀏覽器
    participant H as HTTP Handler
    participant C as 引擎 Channel
    participant E as 撮合引擎 goroutine
    participant OB as OrderBook (純邏輯)
    participant K as K 線聚合器
    participant Hub as WebSocket Hub
    participant WS as 所有前端連線

    U->>H: POST /api/order {side, type, price, qty}
    H->>H: 驗證參數 (數量>0、限價需帶價格、side/type 合法)
    alt 參數非法
        H-->>U: 400 + 錯誤訊息 (不進引擎)
    else 參數合法
        H->>C: 送入 Order message
        H-->>U: 200 {order_id, status: accepted}
    end

    Note over E: 引擎 goroutine 持續從 channel 取單,逐筆處理(序列化)
    C->>E: 取出 Order
    E->>OB: 嘗試撮合 (價格優先 / 時間優先)
    loop 對手簿可成交且數量未滿足
        OB->>OB: 以對手掛單(maker)價成交,吃掉排隊最前單
        OB-->>E: 產生 Trade(可能多筆,市價單穿越多檔)
        E->>K: 餵入 Trade
        K->>K: 歸進當前 1s / 1m K 棒,更新 OHLCV
    end
    alt 限價單有剩餘量
        OB->>OB: 剩餘量掛進對應價位排隊
    else 市價單有剩餘量
        OB->>OB: 剩餘量取消 (市價單不掛簿)
    end
    E->>Hub: 發出事件 (trade / book update / candle)
    Hub->>WS: 廣播 {type, data}
    WS-->>U: 前端更新 K 線圖 / 買賣盤
```

機器人下單走的是同一條 `引擎 Channel → 撮合引擎` 路徑,差別只在來源 `source = "bot"`,不經過 HTTP Handler。

## 4. 模組拆解與職責

```
matching-engine/
├── go.mod
├── main.go                      # 進入點:組裝所有元件、啟動 server
├── internal/
│   ├── engine/
│   │   ├── order.go             # Order / Trade / Side / OrderType 等核心型別
│   │   ├── orderbook.go         # Order book 資料結構 + 撮合演算法(純邏輯,無併發)
│   │   ├── engine.go            # 撮合引擎 goroutine:從 channel 取單、呼叫 orderbook、發事件
│   │   └── orderbook_test.go    # 撮合邏輯單元測試(最該測的核心)
│   ├── kline/
│   │   ├── kline.go             # K 棒型別 (OHLCV) + 聚合器(成交 → 1s/1m K 棒)
│   │   └── kline_test.go        # 聚合邏輯單元測試
│   ├── market/
│   │   └── bot.go               # 機器人造市者:公允價隨機漫步 + 雙側掛單
│   └── server/
│       ├── hub.go               # WebSocket Hub:管理連線、廣播事件
│       ├── websocket.go         # WebSocket 連線升級與訊息處理
│       └── http.go              # HTTP 下單 API handler
└── web/
    ├── index.html               # 前端頁面(K 線圖 / 買賣盤 / 下單面板)
    ├── app.js                   # 前端邏輯:連 WebSocket、畫圖、送下單
    └── style.css                # 樣式
```

| 模組 | 做什麼 | 依賴 | 為何獨立 |
|------|--------|------|----------|
| `engine/order.go` | 定義訂單、成交、買賣方向、訂單類型等核心型別 | 無 | 全系統共用詞彙 |
| `engine/orderbook.go` | 純撮合邏輯:掛單、撮合、價格/時間優先 | order.go | 不碰併發/網路,可單獨測試撮合正確性 |
| `engine/engine.go` | 把 orderbook 包進單一 goroutine,channel 收單發事件 | orderbook.go | 唯一管併發處,序列化邊界清楚 |
| `kline/kline.go` | 成交聚合成 1s/1m K 棒 | order.go | 純資料轉換,可獨立測試 |
| `market/bot.go` | 產生機器人訂單丟進 engine | engine | 換策略不影響其他模組 |
| `server/` | WebSocket 廣播 + HTTP 下單,接外界與 engine | engine, kline | 純 I/O 層,撮合邏輯不知 HTTP/WS 存在 |
| `web/` | 前端,Go 用 embed 吐出 | 無 | 與後端透過明確 WS/HTTP 協定溝通 |

設計重點:

- 撮合核心(`orderbook.go`)是純邏輯、零併發、零網路,是最重要也最該測試的部分。
- 併發只鎖在 `engine.go` 一處,其他模組不碰鎖。
- 前後端透過明確協定溝通,可獨立理解。

## 5. 核心資料結構

```go
// 買賣方向
type Side string  // "buy" | "sell"

// 訂單類型
type OrderType string  // "limit" | "market"

// 訂單
type Order struct {
    ID        uint64    // 引擎遞增產生的唯一 ID
    Side      Side      // 買 / 賣
    Type      OrderType // 限價 / 市價
    Price     int64     // 限價單價格(分);市價單忽略
    Quantity  int64     // 數量(股)
    Filled    int64     // 已成交數量
    Source    string    // "user" | "bot"
    CreatedAt int64     // 進入引擎時間(奈秒),決定時間優先
}

// 成交
type Trade struct {
    Price     int64  // 成交價(分)
    Quantity  int64  // 成交量
    Timestamp int64  // 成交時間(奈秒)
    TakerSide Side   // 主動方向,決定 K 線漲跌色
}

// K 棒
type Candle struct {
    Time   int64  // K 棒起始時間(秒,Unix)
    Open   int64
    High   int64
    Low    int64
    Close  int64
    Volume int64
}
```

### Order Book 結構

```go
type OrderBook struct {
    bids *PriceLevels  // 買方:價格由高到低;同價依時間 FIFO
    asks *PriceLevels  // 賣方:價格由低到高;同價依時間 FIFO
    nextOrderID uint64
}
```

- 價格優先:買方先撮合出價最高、賣方先撮合要價最低。
- 時間優先:同價位先到先排隊(FIFO)、先成交。

### 設計重點:價格用整數「分」

金融計算不用 `float64`(浮點誤差,`0.1 + 0.2 != 0.3`),一律用 `int64` 分為單位(100.50 元 = 10050),精確比較與排序,前端顯示時除以 100。

## 6. 通訊協定

### 下單(HTTP POST `/api/order`)

```json
// 請求
{ "side": "buy", "type": "limit", "price": 10050, "quantity": 100 }
// 回應
{ "order_id": 12345, "status": "accepted" }
```

### 行情推送(WebSocket,後端 → 前端)

統一信封 `{type, data}`,前端用一個 `switch(type)` 分派。

```json
// 1. 訂單簿快照/更新
{ "type": "book", "data": {
    "bids": [[10050, 300], [10049, 150]],   // [價格, 該價位總量],由優到劣
    "asks": [[10051, 200], [10052, 400]]
}}

// 2. 成交
{ "type": "trade", "data": {
    "price": 10050, "quantity": 100, "ts": 1718000000000, "taker_side": "buy"
}}

// 3. K 棒更新(1s 與 1m 各推各的)
{ "type": "candle", "data": {
    "interval": "1s",
    "candle": { "time": 1718000000, "open": 10050, "high": 10060,
                "low": 10045, "close": 10055, "volume": 1200 }
}}
```

前端初次連線時,後端先送一份當前狀態快照(目前 order book + 最近 N 根 K 棒),之後走增量更新。

## 7. 撮合演算法

新單進入引擎的處理流程:

### 限價買單(price = P)

1. 看賣方簿最低價 `bestAsk`。
2. 若 `P >= bestAsk` → 以 `bestAsk` 價成交(成交在 maker 掛單價),吃掉該價位排隊最前賣單。
3. 數量未滿足則繼續吃下一檔,價格可能往上穿越多檔,直到買單吃飽或賣價超過 P。
4. 仍有剩餘量 → 以價格 P 掛進買方簿排隊。

### 限價賣單

對稱:看 `bestBid`,`P <= bestBid` 成交,吃買方簿由高到低,剩餘掛賣方簿。

### 市價買單

1. 從 `bestAsk` 一路吃,穿越多檔直到數量滿足。
2. 簿上量不足:成交可成交部分,剩餘量直接取消(市價單不掛簿)。

市價賣單對稱。

### 成交價規則

成交價 = 被吃掉那筆 maker 的價格,taker 享受對手掛出的價格。

### 範例:市價買單穿越多檔

```
賣方簿:  10051 × 200
         10052 × 400
下「市價買 500 股」:
  → 吃 10051 × 200(成交)
  → 吃 10052 × 300(成交,該檔剩 100)
  → 共成交 500 股,產生兩筆 Trade,最新價變 10052
```

## 8. 機器人造市者行為

機器人是獨立 goroutine,定時(每 200~500ms,帶隨機抖動)做:

1. **公允價隨機漫步**:維護 `fairPrice`,每 tick 小機率小幅上下(±1~3 分),偶爾較大跳動,給溫和趨勢。
2. **雙側掛單**:圍繞 `fairPrice` 在買賣兩側各掛幾檔限價單形成價差(買單在 `fairPrice - spread` 往下、賣單在 `fairPrice + spread` 往上)。
3. **主動成交**:偶爾下市價單吃掉對手掛單,製造真實成交、推動最新價,讓 K 棒有 OHLC 變化。
4. **數量隨機**:每筆掛單量區間內隨機,讓深度自然。

效果:盤面隨時有可成交對手、價格溫和波動、秒級 K 棒持續長出。所有參數(tick 頻率、spread、漫步幅度、下單量)集中為可調設定。

機器人與使用者一樣只往 channel 送單,不碰 order book,雙方在引擎內公平依價格/時間優先競爭。

## 9. 啟動方式

```bash
go run .
# server 啟動於 http://localhost:8080,打開瀏覽器即見盤面,機器人自動造市
```

- 前端用 Go `embed` 把 `web/` 打包進執行檔,`/` 直接吐 `index.html`,零 npm、零 build。
- `lightweight-charts` 以 CDN `<script>` 引入,不需安裝。
- Port 預設 8080,以旗標或常數設定。

## 10. 錯誤處理

| 情境 | 處理方式 |
|------|----------|
| 下單參數非法(負數量、限價缺價格、未知 side/type) | HTTP handler 驗證,回 400 + 明確訊息,不進引擎 |
| 市價單簿上量不足 | 成交可成交部分,剩餘自動取消,回報實際結果(非錯誤) |
| WebSocket 連線中斷 | 後端清掉該連線;前端自動重連並重拉快照 |
| 前端送來爆量/壞訊息 | handler 層擋下,引擎只收乾淨 message |
| 引擎 channel 滿載 | channel 設緩衝;極端情況回 503(local 幾乎不會發生) |

原則:所有驗證擋在引擎之外,撮合引擎只處理已驗證的乾淨訂單。錯誤要嘛明確回報,要嘛是預期內業務結果(如市價部分成交),不靜默吞掉。

## 11. 測試策略

| 層級 | 測什麼 | 怎麼測 |
|------|--------|--------|
| 撮合核心(最重要) | 價格優先、時間優先、限價撮合、市價穿越多檔、市價剩餘取消、部分成交 | `orderbook_test.go` 純單元測試 |
| K 線聚合 | 成交正確歸進對應秒/分 K 棒、OHLCV 計算、跨時間窗切棒 | `kline_test.go` 純單元測試 |
| 整合(輕量) | 下單 API → 引擎 → 事件流 跑通 | 小整合測試,送單後檢查事件 |

撮合核心是純邏輯函式,採 TDD 先寫測試再實作,確保撮合規則百分百正確。機器人與前端以手動驗證為主。

## 12. 交付物總覽

- Go 後端(撮合引擎 + K 線 + 機器人 + WS/HTTP server)
- 原生前端(K 線圖、買賣盤、下單面板)
- `go run .` 一鍵同時起前後端
- 設計文件(本文件,含下單流程 Mermaid sequence diagram)
- 根目錄 `CLAUDE.md`(專案架構與開發慣例)
- 撮合核心與 K 線聚合的單元測試
