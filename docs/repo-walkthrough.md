# Repo 導讀:撮合系統怎麼運作

這份文件帶你從一筆 order 進來,一路看到推給前端,釐清整個邏輯。
所有行號對應實際程式碼,可邊讀邊對照。

---

## 一、全景:三個角色,一條 channel

核心觀念只有一句:

> **所有想改動 order book 的人,都不能直接碰它,只能「丟訊息」進一條 channel,由唯一一個 goroutine 排隊處理。**

```
   你(瀏覽器)              機器人 bot
        │                      │
   HTTP POST /api/order    直接呼叫
        │                      │
        ▼                      ▼
   eng.Submit(order) ──────────┘        ← 兩者都走這個入口
        │
        ▼
   ┌─────────────────┐
   │  e.in channel   │  ← 一條有緩衝的隊伍 (engine.go:50, 62)
   └─────────────────┘
        │  (一次取一筆)
        ▼
   ┌──────────────────────────────────┐
   │  Engine.Run() 單一 goroutine      │  ← 唯一能改 order book 的人 (engine.go:79)
   │  撮合 → 產生成交 → 聚合K線 → 發事件 │
   └──────────────────────────────────┘
        │  (發出 Event)
        ▼
   ┌─────────────────┐
   │  e.out channel  │  (engine.go:51)
   └─────────────────┘
        │
        ▼
   Hub.Pump() → Hub.Broadcast() → 每個瀏覽器的 WebSocket
```

**為什麼這樣設計?**
撮合必須嚴格照「價格優先、時間優先」順序。如果你的單和機器人的單同時動到
order book,順序錯亂就撮合錯了。用「單一 goroutine 排隊處理」天然保證一次
只處理一筆,不需要任何鎖。這就是 `engine.go:45` 註解寫的
*"only its Run goroutine mutates them"*。

---

## 二、一筆 order 的生命週期

假設你在前端下了一筆「**限價買 100 股 @ 100.50**」。

### 步驟 1:進入後端,先驗證(`internal/server/http.go`)

你的下單先到 `OrderHandler`(`http.go:44`):

1. `http.go:51` 解析 JSON `{side, type, price, quantity}`
2. `http.go:55` 呼叫 `validateOrder()` 把關 —— 這就是「**驗證擋在引擎之外**」
   的設計:非法的單(負數量、限價缺價、未知方向)在這裡就回 `400`,
   **根本進不了引擎**(`http.go:28-33`)
3. 驗證通過後,`http.go:60` 呼叫 `eng.Submit(o)`,並回 `{"status":"accepted"}`

> **關鍵:價格用整數「分」。** 100.50 元在 wire 上是 `10050`。整個後端都用
> `int64` 分,絕不用浮點數(避免 `0.1+0.2≠0.3` 的誤差)。前端顯示時才除以 100。

### 步驟 2:丟進 channel 排隊(`internal/engine/engine.go`)

```go
// engine.go:69
func (e *Engine) Submit(o *Order) {
    e.in <- o          // 只是把訂單丟進隊伍,立刻返回
}
```

`Submit` 做的事極簡單——把訂單塞進 `e.in` channel 就走。它**不撮合、不碰
order book**。你(HTTP handler 的 goroutine)和機器人(bot 的 goroutine)
都呼叫這個,所以兩邊的單都進同一條隊伍。

### 步驟 3:引擎 goroutine 取單處理(`engine.go:79` Run)

```go
// engine.go:79
func (e *Engine) Run() {
    for {
        select {
        case o, ok := <-e.in:        // ← 從隊伍取出一筆訂單
            e.process(o)             //   處理它
        case reply := <-e.snapReq:   // ← (或) 有人要初始快照
            ...
        }
    }
}
```

這是整個系統的**心臟**,也是**唯一一個會改 order book 的 goroutine**。它用
`select` 同時聽兩件事:有新訂單就 `process`,有人要快照就回快照。因為只有
它一個在跑,訂單天然一筆一筆按順序處理。

### 步驟 4:撮合(`engine.go:99` process → `orderbook.go:94` Submit)

```go
// engine.go:99
func (e *Engine) process(o *Order) {
    e.nextID++                          // 指派唯一遞增 ID
    o.ID = e.nextID
    o.CreatedAt = time.Now().UnixNano() // 蓋時間戳(決定「時間優先」)

    trades := e.book.Submit(o)          // ← 真正撮合,回傳成交清單
    for _, tr := range trades {
        e.emit(...trade event...)       // 每筆成交發一個 trade 事件
        e.foldCandle(e.sec, "1s", tr)   // 餵給 1秒 K線
        e.foldCandle(e.min, "1m", tr)   // 餵給 1分 K線
    }
    bids, asks := e.book.Snapshot(bookDepth)
    e.emit(...book event...)            // 撮合後發一個 book 更新
}
```

注意 **ID 和時間戳是在這裡才蓋的**(`engine.go:100-102`),不是下單者給的
——因為要在「序列化的這一刻」決定先後,才公平。

---

## 三、撮合本身怎麼做到?(`internal/engine/orderbook.go`,最核心)

### 資料結構

order book 的結構很簡單(`orderbook.go:14`):

```go
type OrderBook struct {
    bids map[int64]*priceLevel  // 買方:價格 → 該價位的訂單隊伍
    asks map[int64]*priceLevel  // 賣方:價格 → 該價位的訂單隊伍
}
```

每個 `priceLevel`(`orderbook.go:6`)是「同一個價格上的一排訂單,先到的
排前面(FIFO)」:

```go
type priceLevel struct {
    price  int64
    orders []*Order  // index 0 是最早的(時間優先)
    total  int64     // 這個價位的總剩餘量(給快照用,避免每次重算)
}
```

### 用視覺化理解 order book

你的「限價買 100 @ 10050」進來時,簿上長這樣:

```
        賣方 asks (要賣的人,價格低到高 = best 在最上)
        ┌──────────────────────────┐
        │ 10052  ×400              │
        │ 10051  ×200  ← best ask  │  ← 賣方最便宜的,優先被買
        ├──────────────────────────┤  ← 價差 (spread)
你買→   │ 10050  ×300  ← best bid  │  ← 買方最貴的,優先被賣
        │ 10049  ×150              │
        └──────────────────────────┘
        買方 bids (要買的人,價格高到低 = best 在最上)
```

### 撮合演算法(`orderbook.go:94` Submit)逐步拆解

```go
func (b *OrderBook) Submit(o *Order) []Trade {
    // 1. 決定要吃「對手簿」哪一側
    getPrices := b.sortedAskPrices  // 我是買單 → 去吃賣方
    opp := b.asks
    if o.Side == Sell {             // 我是賣單 → 去吃買方
        getPrices = b.sortedBidPrices
        opp = b.bids
    }

    // 2. 不斷吃,直到我吃飽 或 沒對手可吃
    for o.Remaining() > 0 {
        prices := getPrices()       // 對手簿的價格,best 排第一
        best := prices[0]

        // 3. 價格交不交叉?(買單:我出價 >= 賣方要價 才成交)
        if !priceCrosses(o.Side, o.Price, best, isMarket) {
            break                   // 交不到 → 停
        }

        // 4. 吃這個價位的隊伍,從最早的開始(時間優先)
        lvl := opp[best]
        for len(lvl.orders) > 0 && o.Remaining() > 0 {
            maker := lvl.orders[0]              // 隊伍最前面那筆
            qty := min64(o.Remaining(), maker.Remaining())  // 能成交多少
            o.Filled += qty
            maker.Filled += qty
            trades = append(trades, Trade{
                Price: maker.Price,             // ★ 成交在「掛單者(maker)」的價格
                ...
            })
            if maker.Remaining() == 0 {
                lvl.orders = lvl.orders[1:]     // 這筆吃完了,移出隊伍
            }
        }
    }

    // 5. 限價單沒吃完的剩餘量 → 掛進簿裡排隊;市價單 → 丟棄
    if o.Remaining() > 0 && !isMarket {
        b.rest(o)
    }
    return trades
}
```

**三個關鍵規則,對照程式碼:**

| 規則 | 在哪 | 意思 |
|------|------|------|
| **價格優先** | `getPrices()` 排序 + `prices[0]` | 永遠先撮合對手最好的價(買單先吃最便宜的賣) |
| **時間優先** | `lvl.orders[0]`(FIFO) | 同價位,先掛的先成交 |
| **成交在 maker 價** | `Price: maker.Price` | 你主動吃單(taker),享受對方掛出的價格 |

**市價單穿越多檔**:外層 `for` 迴圈會持續吃下一個價位(`prices[0]` 每輪重取),
所以一筆市價買 500 股,可以吃完 `10051×200` 再吃 `10052×300`——產生
**兩筆 Trade**,價格一路往上。市價單吃不完的部分直接丟棄
(`orderbook.go:138` 的 `!isMarket` 條件),不會掛在簿上。

#### 具體例子:市價買 500 股穿越兩檔

```
撮合前賣方簿:   10051 ×200
                10052 ×400

下「市價買 500」:
  輪 1: best=10051, 吃 200  → Trade{price:10051, qty:200}, 剩餘 300, 該檔清空移除
  輪 2: best=10052, 吃 300  → Trade{price:10052, qty:300}, 剩餘 0,  該檔剩 100
  結束: 共 2 筆成交,最新價 = 10052

撮合後賣方簿:   10052 ×100
```

---

## 四、推給前端的是什麼?(三 + 一種事件)

引擎撮合後,透過 `e.emit()` 發出 `Event`,經由 `Hub.Broadcast`
(`hub.go:50`)包成統一信封推給瀏覽器:

```json
{ "type": "...", "data": {...} }
```

前端用一個 `switch(type)` 分派。一共四種:

| type | 何時發 | data 內容 | 前端拿來做什麼 |
|------|--------|-----------|---------------|
| **`snapshot`** | 你**剛連上**時,只發一次(`engine.go:89`) | `{book, candles_1s[], candles_1m[]}` | 一連上就有歷史 K 棒 + 當前買賣盤 |
| **`trade`** | 每產生一筆成交(`engine.go:106`) | `{price, quantity, ts, taker_side}` | 更新「最新成交價」 |
| **`book`** | 每處理完一筆訂單(`engine.go:113`) | `{bids:[[價,量]...], asks:[[價,量]...]}` | 重畫買賣盤 |
| **`candle`** | 每筆成交後(`engine.go:132,134`) | `{interval:"1s"\|"1m", candle:{time,open,high,low,close,volume}}` | 更新 K 線那根棒子 |

**`book` 資料長這樣**(`orderbook.go:145` Snapshot 產生):

```json
{
  "bids": [[10050,300],[10049,150]],   // [價格, 該價位總量],最好的排第一
  "asks": [[10051,200],[10052,400]]
}
```

**`candle` 資料**(K 線那根棒):`time` 是棒子起始秒、`open/high/low/close`
開高低收、`volume` 成交量。每筆成交都會更新「當前這根」棒子,跨秒時舊棒
收掉、開新棒。

### 為什麼初始要送 snapshot?

新連上的瀏覽器對「目前盤面長怎樣、過去走勢如何」一無所知。`ServeWS`
(`websocket.go:34`)在進入推送迴圈前,先呼叫 `eng.SnapshotEvent()` 跟引擎
goroutine 要一份當前 order book + 最近 K 棒歷史,直接寫給該連線。這就是
「一連上就看到歷史 K 線」的來源。之後才走增量更新(book / trade / candle)。

---

## 五、循序圖(下單到內部處理)

```mermaid
sequenceDiagram
    autonumber
    participant U as 使用者瀏覽器
    participant H as HTTP Handler (http.go)
    participant C as 引擎 Channel (e.in)
    participant E as 撮合引擎 goroutine (Run)
    participant OB as OrderBook (orderbook.go)
    participant K as K線聚合器 (kline)
    participant Hub as WebSocket Hub (hub.go)
    participant WS as 所有前端連線

    U->>H: POST /api/order {side,type,price,quantity}
    H->>H: validateOrder() 驗證
    alt 參數非法
        H-->>U: 400 + 錯誤訊息 (不進引擎)
    else 參數合法
        H->>C: eng.Submit(order)
        H-->>U: 200 {status: accepted}
    end

    Note over E: Run goroutine 持續從 channel 取單,逐筆處理(序列化)
    C->>E: 取出 Order
    E->>E: 蓋 ID + CreatedAt 時間戳
    E->>OB: book.Submit(o) 撮合(價格優先/時間優先)
    loop 對手簿可成交且未滿足
        OB->>OB: 以 maker 價成交,吃隊伍最前單
        OB-->>E: 回傳 Trade(市價單可能多筆)
        E->>K: foldCandle 餵入 1s / 1m 聚合器
    end
    alt 限價單有剩餘
        OB->>OB: 剩餘量掛進簿排隊
    else 市價單有剩餘
        OB->>OB: 剩餘量丟棄
    end
    E->>Hub: emit trade / candle / book 事件
    Hub->>WS: Broadcast {type, data}
    WS-->>U: 前端更新 K線圖 / 買賣盤 / 最新價
```

機器人下單走同一條 `Channel → Run` 路徑,只差來源 `source="bot"`、不經
HTTP Handler。

---

## 六、怎麼「看」資料流(實際操作)

### 方法 A:瀏覽器 DevTools 看 WebSocket(最直觀)

1. `go run .` 開 server
2. 開 <http://localhost:8080>,按 F12 → Network → WS → 點 `/ws` 連線 → Messages
3. 你會看到一筆筆 `{type:"trade",...}`、`{type:"book",...}`、
   `{type:"candle",...}` 即時跳出來——這就是後端推給前端的原始資料

### 方法 B:用 curl 看下單回應

```bash
curl -X POST http://localhost:8080/api/order \
  -H 'Content-Type: application/json' \
  -d '{"side":"buy","type":"limit","price":10050,"quantity":100}'
# 回 {"status":"accepted"}
```

### 方法 C:讀測試檔(最推薦,看懂邏輯)

測試檔就是「用例子說明邏輯」的最佳文件:

- `internal/engine/orderbook_test.go`
  - `TestMarketBuySweepsMultipleLevels` → 市價穿越多檔
  - `TestTimePriorityFIFO` → 時間優先
  - `TestLimitCrossMatchesAtMakerPrice` → 成交在 maker 價
- `internal/kline/kline_test.go` → 成交怎麼變成 K 棒

---

## 七、建議的閱讀順序

要徹底理解這個 repo,照這個順序讀:

1. **`internal/engine/order.go`** — 先認識詞彙(Order, Trade, Side, OrderType)
2. **`internal/engine/orderbook.go`** — 撮合核心(配第三節的視覺化圖)
3. **`internal/engine/orderbook_test.go`** — 用測試例子驗證理解
4. **`internal/engine/engine.go`** — channel + goroutine 怎麼包住 orderbook
5. **`internal/server/hub.go` + `http.go` + `websocket.go`** — 外界怎麼接進來、
   事件怎麼推出去
6. **`web/app.js`** — 前端怎麼收這些事件畫圖

---

## 八、檔案責任速查

| 檔案 | 做什麼 |
|------|--------|
| `internal/engine/order.go` | 核心型別:Order / Trade / Side / OrderType |
| `internal/engine/orderbook.go` | 純撮合邏輯(價格/時間優先),無併發 |
| `internal/engine/engine.go` | 單 goroutine 引擎:channel 收單、發事件、串 K 線 |
| `internal/kline/kline.go` | 成交聚合成 1s/1m K 棒 + 歷史緩衝 |
| `internal/market/bot.go` | 造市機器人:公允價漫步 + 雙側掛單 |
| `internal/server/hub.go` | WebSocket 廣播:管理連線、推事件 |
| `internal/server/websocket.go` | WS 連線升級 + 初始快照 + 推送迴圈 |
| `internal/server/http.go` | HTTP 下單 API + 邊界驗證 |
| `web/index.html / app.js / style.css` | 前端:K 線圖 / 買賣盤 / 下單面板 |
| `main.go` | 組裝所有元件、啟動 server |

更深入的設計背景見:

- 設計 spec:`docs/superpowers/specs/2026-06-17-matching-engine-design.md`
- 實作計畫:`docs/superpowers/plans/2026-06-17-matching-engine.md`
