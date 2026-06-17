# Matching Engine Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a local stock matching-engine simulator: Go backend (single-goroutine actor matching engine + market-maker bot) and a native HTML/JS frontend showing K-line chart, order book, and an order-entry panel.

**Architecture:** All order mutations are serialized through one engine goroutine fed by a channel (actor model, lock-free). Orders arrive from an HTTP endpoint (user) and a bot goroutine. Matches produce trades that feed a K-line aggregator; all market events are broadcast to browsers over WebSocket. Frontend is served as embedded static files.

**Tech Stack:** Go (stdlib `net/http`, `embed`), `nhooyr.io/websocket` for WebSocket, native HTML/JS + TradingView `lightweight-charts` (CDN) on the frontend.

## Global Constraints

- Go module path: `matchingengine`
- Symbol: `RICE` (single instrument)
- Prices are `int64` in **cents** (100.00 = 10000). Never use float for price/quantity math.
- Initial bot fair price: `10000` cents (100.00).
- Server port: `8080`.
- Order book is mutated ONLY by the engine goroutine. All other code sends messages; never touch the book directly.
- Validation happens at the HTTP/message boundary; the engine only receives clean orders.
- Code comments in English. Commit after each task.
- WebSocket envelope: every server→client message is `{"type": string, "data": object}`.

## File Structure

| File | Responsibility |
|------|----------------|
| `go.mod` | Module definition + deps |
| `main.go` | Wire all components, start HTTP server |
| `internal/engine/order.go` | Core types: Side, OrderType, Order, Trade |
| `internal/engine/orderbook.go` | Pure matching logic, price/time priority |
| `internal/engine/orderbook_test.go` | Matching unit tests |
| `internal/engine/engine.go` | Engine goroutine: channel intake, event emission |
| `internal/engine/engine_test.go` | Engine integration test |
| `internal/kline/kline.go` | Candle type + 1s/1m aggregator |
| `internal/kline/kline_test.go` | Aggregation unit tests |
| `internal/market/bot.go` | Market-maker bot |
| `internal/server/hub.go` | WebSocket hub: connections + broadcast |
| `internal/server/websocket.go` | WS upgrade + per-connection write loop |
| `internal/server/http.go` | HTTP order endpoint + static file serving |
| `web/index.html` | Page layout |
| `web/app.js` | WS client, chart, order book render, order submit |
| `web/style.css` | Styling |
| `CLAUDE.md` | Project conventions for future agents |

---

### Task 1: Project skeleton

**Files:**
- Create: `go.mod`
- Create: `main.go`

**Interfaces:**
- Consumes: nothing
- Produces: a runnable `main` package that starts an HTTP server on `:8080`.

- [ ] **Step 1: Create go.mod**

```
module matchingengine

go 1.22
```

- [ ] **Step 2: Create a minimal main.go**

```go
package main

import (
	"log"
	"net/http"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})
	log.Println("matching-engine listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", mux))
}
```

- [ ] **Step 3: Verify it builds and runs**

Run: `go build ./... && go vet ./...`
Expected: no output, exit 0.

- [ ] **Step 4: Commit**

```bash
git add go.mod main.go
git commit -m "Add project skeleton with health endpoint"
```

---

### Task 2: Core domain types

**Files:**
- Create: `internal/engine/order.go`

**Interfaces:**
- Produces:
  - `type Side string` with consts `Buy Side = "buy"`, `Sell Side = "sell"`
  - `type OrderType string` with consts `Limit OrderType = "limit"`, `Market OrderType = "market"`
  - `type Order struct { ID uint64; Side Side; Type OrderType; Price int64; Quantity int64; Filled int64; Source string; CreatedAt int64 }`
  - `func (o *Order) Remaining() int64` returns `Quantity - Filled`
  - `type Trade struct { Price int64; Quantity int64; Timestamp int64; TakerSide Side }`

- [ ] **Step 1: Write order.go**

```go
package engine

// Side is the direction of an order.
type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// OrderType distinguishes limit from market orders.
type OrderType string

const (
	Limit  OrderType = "limit"
	Market OrderType = "market"
)

// Order is a single buy or sell instruction. Price is in cents.
type Order struct {
	ID        uint64
	Side      Side
	Type      OrderType
	Price     int64 // cents; ignored for market orders
	Quantity  int64
	Filled    int64
	Source    string // "user" | "bot"
	CreatedAt int64  // unix nanoseconds; decides time priority
}

// Remaining returns the unfilled quantity.
func (o *Order) Remaining() int64 {
	return o.Quantity - o.Filled
}

// Trade is a single match between two orders. Price is the maker's price.
type Trade struct {
	Price     int64
	Quantity  int64
	Timestamp int64
	TakerSide Side
}
```

- [ ] **Step 2: Verify it builds**

Run: `go build ./...`
Expected: exit 0.

- [ ] **Step 3: Commit**

```bash
git add internal/engine/order.go
git commit -m "Add core domain types: Order, Trade, Side, OrderType"
```

---

### Task 3: OrderBook matching logic (pure, no concurrency)

This is the core of the system. Build it TDD-first. The book holds resting
limit orders and matches incoming orders by price priority then time priority.

**Files:**
- Create: `internal/engine/orderbook.go`
- Test: `internal/engine/orderbook_test.go`

**Interfaces:**
- Consumes: `Order`, `Trade`, `Side`, `OrderType` from Task 2.
- Produces:
  - `type OrderBook struct{ ... }`
  - `func NewOrderBook() *OrderBook`
  - `func (b *OrderBook) Submit(o *Order) []Trade` — matches `o` against the
    book, returns trades produced (possibly empty). Limit remainder rests in
    the book; market remainder is discarded. `o.ID` and `o.CreatedAt` are
    assumed already set by the caller.
  - `func (b *OrderBook) Snapshot(depth int) (bids, asks [][2]int64)` —
    aggregated `[price, totalQty]` levels, best-first, up to `depth` levels.
  - `func (b *OrderBook) BestBid() (int64, bool)` and
    `func (b *OrderBook) BestAsk() (int64, bool)`.

- [ ] **Step 1: Write the failing tests**

```go
package engine

import "testing"

func mkLimit(id uint64, side Side, price, qty int64) *Order {
	return &Order{ID: id, Side: side, Type: Limit, Price: price, Quantity: qty, CreatedAt: int64(id)}
}

func mkMarket(id uint64, side Side, qty int64) *Order {
	return &Order{ID: id, Side: side, Type: Market, Quantity: qty, CreatedAt: int64(id)}
}

func TestRestingLimitNoMatch(t *testing.T) {
	b := NewOrderBook()
	trades := b.Submit(mkLimit(1, Buy, 10000, 100))
	if len(trades) != 0 {
		t.Fatalf("expected no trades, got %d", len(trades))
	}
	bid, ok := b.BestBid()
	if !ok || bid != 10000 {
		t.Fatalf("expected best bid 10000, got %d ok=%v", bid, ok)
	}
}

func TestLimitCrossMatchesAtMakerPrice(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Sell, 10010, 100)) // resting ask (maker)
	trades := b.Submit(mkLimit(2, Buy, 10020, 100)) // aggressive buy (taker)
	if len(trades) != 1 {
		t.Fatalf("expected 1 trade, got %d", len(trades))
	}
	if trades[0].Price != 10010 {
		t.Fatalf("expected trade at maker price 10010, got %d", trades[0].Price)
	}
	if trades[0].Quantity != 100 {
		t.Fatalf("expected qty 100, got %d", trades[0].Quantity)
	}
	if trades[0].TakerSide != Buy {
		t.Fatalf("expected taker side buy, got %s", trades[0].TakerSide)
	}
	if _, ok := b.BestAsk(); ok {
		t.Fatalf("expected ask side empty after full fill")
	}
}

func TestTimePriorityFIFO(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Sell, 10010, 50)) // first in queue at 10010
	b.Submit(mkLimit(2, Sell, 10010, 50)) // second in queue at 10010
	trades := b.Submit(mkLimit(3, Buy, 10010, 50))
	if len(trades) != 1 || trades[0].Quantity != 50 {
		t.Fatalf("expected single 50-qty trade, got %#v", trades)
	}
	// order 1 should be fully consumed; order 2 (50) remains as best ask
	ask, ok := b.BestAsk()
	if !ok || ask != 10010 {
		t.Fatalf("expected best ask still 10010, got %d ok=%v", ask, ok)
	}
	_, asks := b.Snapshot(10)
	if len(asks) != 1 || asks[0][1] != 50 {
		t.Fatalf("expected one ask level of qty 50, got %#v", asks)
	}
}

func TestMarketBuySweepsMultipleLevels(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Sell, 10051, 200))
	b.Submit(mkLimit(2, Sell, 10052, 400))
	trades := b.Submit(mkMarket(3, Buy, 500))
	if len(trades) != 2 {
		t.Fatalf("expected 2 trades, got %d (%#v)", len(trades), trades)
	}
	if trades[0].Price != 10051 || trades[0].Quantity != 200 {
		t.Fatalf("trade0 wrong: %#v", trades[0])
	}
	if trades[1].Price != 10052 || trades[1].Quantity != 300 {
		t.Fatalf("trade1 wrong: %#v", trades[1])
	}
	ask, _ := b.BestAsk()
	if ask != 10052 {
		t.Fatalf("expected best ask 10052, got %d", ask)
	}
	_, asks := b.Snapshot(10)
	if asks[0][1] != 100 {
		t.Fatalf("expected 100 left at 10052, got %d", asks[0][1])
	}
}

func TestMarketRemainderDiscarded(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Sell, 10051, 100))
	trades := b.Submit(mkMarket(2, Buy, 500)) // only 100 available
	if len(trades) != 1 || trades[0].Quantity != 100 {
		t.Fatalf("expected single 100 trade, got %#v", trades)
	}
	if _, ok := b.BestAsk(); ok {
		t.Fatalf("ask side should be empty")
	}
	if _, ok := b.BestBid(); ok {
		t.Fatalf("market remainder must NOT rest on the book")
	}
}

func TestPartialFillRestsRemainder(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Sell, 10010, 30))
	trades := b.Submit(mkLimit(2, Buy, 10010, 100)) // 30 fills, 70 rests
	if len(trades) != 1 || trades[0].Quantity != 30 {
		t.Fatalf("expected 30 fill, got %#v", trades)
	}
	bid, ok := b.BestBid()
	if !ok || bid != 10010 {
		t.Fatalf("expected remainder resting at bid 10010, got %d ok=%v", bid, ok)
	}
	bids, _ := b.Snapshot(10)
	if bids[0][1] != 70 {
		t.Fatalf("expected 70 resting, got %d", bids[0][1])
	}
}

func TestPricePriorityBuyHitsLowestAsk(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Sell, 10052, 100))
	b.Submit(mkLimit(2, Sell, 10050, 100)) // better (lower) ask
	trades := b.Submit(mkLimit(3, Buy, 10052, 100))
	if trades[0].Price != 10050 {
		t.Fatalf("expected match at lowest ask 10050, got %d", trades[0].Price)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/engine/ -run TestRestingLimitNoMatch -v`
Expected: FAIL / build error (`NewOrderBook` undefined).

- [ ] **Step 3: Implement orderbook.go (see next step's code)**

(Implementation in Step 4 — keep this checkbox and Step 4 together.)

- [ ] **Step 4: Write orderbook.go**

```go
package engine

import "sort"

// priceLevel is a FIFO queue of resting orders at one price.
type priceLevel struct {
	price  int64
	orders []*Order // FIFO: index 0 is oldest
	total  int64    // sum of remaining quantity, kept in sync
}

// OrderBook holds resting limit orders for one instrument.
// It is NOT safe for concurrent use; the engine goroutine owns it.
type OrderBook struct {
	bids map[int64]*priceLevel // price -> level
	asks map[int64]*priceLevel
}

// NewOrderBook returns an empty book.
func NewOrderBook() *OrderBook {
	return &OrderBook{
		bids: make(map[int64]*priceLevel),
		asks: make(map[int64]*priceLevel),
	}
}

// sortedBidPrices returns bid prices high-to-low (best first).
func (b *OrderBook) sortedBidPrices() []int64 {
	ps := make([]int64, 0, len(b.bids))
	for p := range b.bids {
		ps = append(ps, p)
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i] > ps[j] })
	return ps
}

// sortedAskPrices returns ask prices low-to-high (best first).
func (b *OrderBook) sortedAskPrices() []int64 {
	ps := make([]int64, 0, len(b.asks))
	for p := range b.asks {
		ps = append(ps, p)
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i] < ps[j] })
	return ps
}

// BestBid returns the highest bid price.
func (b *OrderBook) BestBid() (int64, bool) {
	ps := b.sortedBidPrices()
	if len(ps) == 0 {
		return 0, false
	}
	return ps[0], true
}

// BestAsk returns the lowest ask price.
func (b *OrderBook) BestAsk() (int64, bool) {
	ps := b.sortedAskPrices()
	if len(ps) == 0 {
		return 0, false
	}
	return ps[0], true
}

// rest inserts the order's remaining quantity onto its own side.
func (b *OrderBook) rest(o *Order) {
	side := b.bids
	if o.Side == Sell {
		side = b.asks
	}
	lvl := side[o.Price]
	if lvl == nil {
		lvl = &priceLevel{price: o.Price}
		side[o.Price] = lvl
	}
	lvl.orders = append(lvl.orders, o)
	lvl.total += o.Remaining()
}

// priceCrosses reports whether a taker at takerPrice can trade against a
// resting order at makerPrice. For market orders pass crossAll=true.
func priceCrosses(takerSide Side, takerPrice, makerPrice int64, crossAll bool) bool {
	if crossAll {
		return true
	}
	if takerSide == Buy {
		return takerPrice >= makerPrice
	}
	return takerPrice <= makerPrice
}

// Submit matches an incoming order against the book and returns trades.
// Limit remainder rests; market remainder is discarded.
func (b *OrderBook) Submit(o *Order) []Trade {
	var trades []Trade
	isMarket := o.Type == Market

	// opposite side maps + price ordering
	getPrices := b.sortedAskPrices
	opp := b.asks
	if o.Side == Sell {
		getPrices = b.sortedBidPrices
		opp = b.bids
	}

	for o.Remaining() > 0 {
		prices := getPrices()
		if len(prices) == 0 {
			break
		}
		best := prices[0]
		if !priceCrosses(o.Side, o.Price, best, isMarket) {
			break
		}
		lvl := opp[best]
		// consume FIFO at this level
		for len(lvl.orders) > 0 && o.Remaining() > 0 {
			maker := lvl.orders[0]
			qty := min64(o.Remaining(), maker.Remaining())
			o.Filled += qty
			maker.Filled += qty
			lvl.total -= qty
			trades = append(trades, Trade{
				Price:     maker.Price,
				Quantity:  qty,
				Timestamp: o.CreatedAt,
				TakerSide: o.Side,
			})
			if maker.Remaining() == 0 {
				lvl.orders = lvl.orders[1:]
			}
		}
		if len(lvl.orders) == 0 {
			delete(opp, best)
		}
	}

	if o.Remaining() > 0 && !isMarket {
		b.rest(o)
	}
	return trades
}

// Snapshot returns aggregated [price, totalQty] levels best-first.
func (b *OrderBook) Snapshot(depth int) (bids, asks [][2]int64) {
	for _, p := range b.sortedBidPrices() {
		if len(bids) >= depth {
			break
		}
		bids = append(bids, [2]int64{p, b.bids[p].total})
	}
	for _, p := range b.sortedAskPrices() {
		if len(asks) >= depth {
			break
		}
		asks = append(asks, [2]int64{p, b.asks[p].total})
	}
	return bids, asks
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
```

- [ ] **Step 5: Run all engine tests to verify they pass**

Run: `go test ./internal/engine/ -v`
Expected: all PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/engine/orderbook.go internal/engine/orderbook_test.go
git commit -m "Add order book with price/time priority matching"
```

---

### Task 4: K-line aggregator (pure)

Aggregates trades into OHLCV candles for a given interval (1s, 1m). Build TDD-first.

**Files:**
- Create: `internal/kline/kline.go`
- Test: `internal/kline/kline_test.go`

**Interfaces:**
- Consumes: nothing from other packages (takes price/qty/timestamp as plain args to stay decoupled from `engine`).
- Produces:
  - `type Candle struct { Time int64; Open int64; High int64; Low int64; Close int64; Volume int64 }`
  - `type Aggregator struct{ ... }`
  - `func NewAggregator(intervalSec int64) *Aggregator`
  - `func (a *Aggregator) Add(tsNano, price, qty int64) (closed *Candle, current Candle)` —
    folds a trade in. If the trade opens a new bucket, the previous bucket is
    returned as `closed` (non-nil); `current` is always the up-to-date candle.
  - `func (a *Aggregator) Current() (Candle, bool)` — current candle if any.
  - `func (a *Aggregator) Snapshot() []Candle` — recent closed candles
    (capped at maxHistory) plus the in-progress one, oldest first. Used to
    seed a newly connected client with chart history.

- [ ] **Step 1: Write the failing tests**

```go
package kline

import "testing"

const sec = int64(1_000_000_000) // one second in nanoseconds

func TestSingleTradeOpensCandle(t *testing.T) {
	a := NewAggregator(1)
	closed, cur := a.Add(5*sec, 10000, 100)
	if closed != nil {
		t.Fatalf("expected no closed candle on first trade")
	}
	if cur.Time != 5 || cur.Open != 10000 || cur.High != 10000 || cur.Low != 10000 || cur.Close != 10000 || cur.Volume != 100 {
		t.Fatalf("unexpected candle %#v", cur)
	}
}

func TestOHLCWithinSameBucket(t *testing.T) {
	a := NewAggregator(1)
	a.Add(5*sec, 10000, 100)
	a.Add(5*sec+1, 10050, 50) // high
	a.Add(5*sec+2, 9950, 50)  // low
	_, cur := a.Add(5*sec+3, 10020, 10)
	if cur.Open != 10000 || cur.High != 10050 || cur.Low != 9950 || cur.Close != 10020 {
		t.Fatalf("unexpected OHLC %#v", cur)
	}
	if cur.Volume != 210 {
		t.Fatalf("expected volume 210, got %d", cur.Volume)
	}
}

func TestNewBucketClosesPrevious(t *testing.T) {
	a := NewAggregator(1)
	a.Add(5*sec, 10000, 100)
	closed, cur := a.Add(6*sec, 10100, 20)
	if closed == nil {
		t.Fatalf("expected previous candle to close")
	}
	if closed.Time != 5 || closed.Close != 10000 || closed.Volume != 100 {
		t.Fatalf("unexpected closed candle %#v", *closed)
	}
	if cur.Time != 6 || cur.Open != 10100 || cur.Volume != 20 {
		t.Fatalf("unexpected new candle %#v", cur)
	}
}

func TestMinuteInterval(t *testing.T) {
	a := NewAggregator(60)
	_, cur := a.Add(125*sec, 10000, 100) // 125s -> bucket start 120
	if cur.Time != 120 {
		t.Fatalf("expected bucket time 120, got %d", cur.Time)
	}
}

func TestSnapshotReturnsHistoryPlusCurrent(t *testing.T) {
	a := NewAggregator(1)
	a.Add(5*sec, 10000, 100) // candle @5
	a.Add(6*sec, 10100, 100) // closes @5, opens @6
	a.Add(7*sec, 10200, 100) // closes @6, opens @7 (current)
	snap := a.Snapshot()
	if len(snap) != 3 {
		t.Fatalf("expected 3 candles (2 closed + current), got %d", len(snap))
	}
	if snap[0].Time != 5 || snap[1].Time != 6 || snap[2].Time != 7 {
		t.Fatalf("expected ordered times 5,6,7, got %d,%d,%d", snap[0].Time, snap[1].Time, snap[2].Time)
	}
}

func TestSnapshotEmptyBeforeAnyTrade(t *testing.T) {
	a := NewAggregator(1)
	if snap := a.Snapshot(); len(snap) != 0 {
		t.Fatalf("expected empty snapshot, got %d", len(snap))
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/kline/ -v`
Expected: FAIL (build error, `NewAggregator` undefined).

- [ ] **Step 3: Write kline.go**

```go
package kline

// Candle is an OHLCV bar. Time is the bucket start in unix seconds.
type Candle struct {
	Time   int64
	Open   int64
	High   int64
	Low    int64
	Close  int64
	Volume int64
}

// maxHistory caps how many closed candles are retained for client seeding.
const maxHistory = 300

// Aggregator folds trades into fixed-width candles and keeps recent history.
type Aggregator struct {
	intervalSec int64
	cur         Candle
	have        bool
	history     []Candle // closed candles, oldest first, capped at maxHistory
}

// NewAggregator creates an aggregator for the given interval in seconds.
func NewAggregator(intervalSec int64) *Aggregator {
	return &Aggregator{intervalSec: intervalSec}
}

// bucketStart returns the candle start (unix sec) for a nanosecond timestamp.
func (a *Aggregator) bucketStart(tsNano int64) int64 {
	sec := tsNano / 1_000_000_000
	return sec - (sec % a.intervalSec)
}

// Add folds a trade in. Returns the closed candle (if a new bucket began)
// and the current candle.
func (a *Aggregator) Add(tsNano, price, qty int64) (closed *Candle, current Candle) {
	bucket := a.bucketStart(tsNano)
	if !a.have {
		a.cur = Candle{Time: bucket, Open: price, High: price, Low: price, Close: price, Volume: qty}
		a.have = true
		return nil, a.cur
	}
	if bucket != a.cur.Time {
		prev := a.cur
		a.history = append(a.history, prev)
		if len(a.history) > maxHistory {
			a.history = a.history[len(a.history)-maxHistory:]
		}
		a.cur = Candle{Time: bucket, Open: price, High: price, Low: price, Close: price, Volume: qty}
		return &prev, a.cur
	}
	if price > a.cur.High {
		a.cur.High = price
	}
	if price < a.cur.Low {
		a.cur.Low = price
	}
	a.cur.Close = price
	a.cur.Volume += qty
	return nil, a.cur
}

// Current returns the in-progress candle, if any.
func (a *Aggregator) Current() (Candle, bool) {
	return a.cur, a.have
}

// Snapshot returns recent closed candles plus the in-progress one, oldest
// first. Empty if no trade has been folded yet.
func (a *Aggregator) Snapshot() []Candle {
	if !a.have {
		return nil
	}
	out := make([]Candle, 0, len(a.history)+1)
	out = append(out, a.history...)
	out = append(out, a.cur)
	return out
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/kline/ -v`
Expected: all PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/kline/kline.go internal/kline/kline_test.go
git commit -m "Add K-line OHLCV aggregator with 1s/1m support"
```

---

### Task 5: Matching engine goroutine

Wraps the order book and K-line aggregators behind a single goroutine fed by a
channel. Assigns order IDs and timestamps, runs matching, and emits events.

**Files:**
- Create: `internal/engine/engine.go`
- Test: `internal/engine/engine_test.go`

**Interfaces:**
- Consumes: `OrderBook`, `Order`, `Trade` (Task 3); `kline.NewAggregator`, `kline.Candle` (Task 4).
- Produces:
  - `type Event struct { Type string; Data any }` with type strings
    `"book"`, `"trade"`, `"candle"`.
  - `type BookData struct { Bids [][2]int64 `json:"bids"`; Asks [][2]int64 `json:"asks"` }`
  - `type TradeData struct { Price int64 `json:"price"`; Quantity int64 `json:"quantity"`; TS int64 `json:"ts"`; TakerSide Side `json:"taker_side"` }`
  - `type CandleData struct { Interval string `json:"interval"`; Candle kline.Candle `json:"candle"` }`
  - `type SnapshotData struct { Book BookData `json:"book"`; Candles1s []kline.Candle `json:"candles_1s"`; Candles1m []kline.Candle `json:"candles_1m"` }` — initial-connect payload (event type `"snapshot"`).
  - `type Engine struct{ ... }`
  - `func NewEngine(bufferSize int) *Engine`
  - `func (e *Engine) Submit(o *Order)` — non-blocking-ish enqueue (channel send).
  - `func (e *Engine) Events() <-chan Event` — read-only event stream.
  - `func (e *Engine) Run()` — blocking loop; call in a goroutine.
  - `func (e *Engine) NextID() uint64` — NOT exported for callers; IDs are assigned inside Run. (Callers leave `ID`/`CreatedAt` zero.)

- [ ] **Step 1: Write the failing test**

```go
package engine

import (
	"testing"
	"time"
)

func TestEngineMatchesAndEmitsEvents(t *testing.T) {
	e := NewEngine(64)
	go e.Run()

	e.Submit(&Order{Side: Sell, Type: Limit, Price: 10010, Quantity: 100, Source: "bot"})
	e.Submit(&Order{Side: Buy, Type: Limit, Price: 10010, Quantity: 100, Source: "user"})

	var gotTrade, gotCandle bool
	timeout := time.After(2 * time.Second)
	for !(gotTrade && gotCandle) {
		select {
		case ev := <-e.Events():
			switch ev.Type {
			case "trade":
				td := ev.Data.(TradeData)
				if td.Price != 10010 || td.Quantity != 100 {
					t.Fatalf("unexpected trade %#v", td)
				}
				gotTrade = true
			case "candle":
				gotCandle = true
			}
		case <-timeout:
			t.Fatalf("timed out waiting for events (trade=%v candle=%v)", gotTrade, gotCandle)
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/engine/ -run TestEngineMatchesAndEmitsEvents -v`
Expected: FAIL (build error, `NewEngine` undefined).

- [ ] **Step 3: Write engine.go**

```go
package engine

import (
	"time"

	"matchingengine/internal/kline"
)

// Event is a market event broadcast to clients.
type Event struct {
	Type string
	Data any
}

// BookData is an order book snapshot payload.
type BookData struct {
	Bids [][2]int64 `json:"bids"`
	Asks [][2]int64 `json:"asks"`
}

// TradeData is a trade payload.
type TradeData struct {
	Price     int64 `json:"price"`
	Quantity  int64 `json:"quantity"`
	TS        int64 `json:"ts"`
	TakerSide Side  `json:"taker_side"`
}

// CandleData is a candle update payload.
type CandleData struct {
	Interval string       `json:"interval"`
	Candle   kline.Candle `json:"candle"`
}

// SnapshotData is the initial payload sent to a newly connected client:
// the current book plus recent candle history for both intervals.
type SnapshotData struct {
	Book      BookData       `json:"book"`
	Candles1s []kline.Candle `json:"candles_1s"`
	Candles1m []kline.Candle `json:"candles_1m"`
}

const bookDepth = 10

// Engine owns the order book and aggregators; only its Run goroutine mutates them.
type Engine struct {
	book    *OrderBook
	sec     *kline.Aggregator
	min     *kline.Aggregator
	in      chan *Order
	out     chan Event
	nextID  uint64
}

// NewEngine creates an engine with the given channel buffer sizes.
func NewEngine(bufferSize int) *Engine {
	return &Engine{
		book: NewOrderBook(),
		sec:  kline.NewAggregator(1),
		min:  kline.NewAggregator(60),
		in:   make(chan *Order, bufferSize),
		out:  make(chan Event, bufferSize),
	}
}

// Submit enqueues an order for matching.
func (e *Engine) Submit(o *Order) {
	e.in <- o
}

// Events returns the read-only event stream.
func (e *Engine) Events() <-chan Event {
	return e.out
}

// Run is the single goroutine that owns all mutable state. Blocking.
func (e *Engine) Run() {
	for o := range e.in {
		e.nextID++
		o.ID = e.nextID
		o.CreatedAt = time.Now().UnixNano()

		trades := e.book.Submit(o)
		for _, tr := range trades {
			e.emit(Event{Type: "trade", Data: TradeData{
				Price: tr.Price, Quantity: tr.Quantity, TS: tr.Timestamp, TakerSide: tr.TakerSide,
			}})
			e.foldCandle(e.sec, "1s", tr)
			e.foldCandle(e.min, "1m", tr)
		}
		bids, asks := e.book.Snapshot(bookDepth)
		e.emit(Event{Type: "book", Data: BookData{Bids: bids, Asks: asks}})
	}
}

// foldCandle adds a trade to an aggregator and emits candle events.
func (e *Engine) foldCandle(a *kline.Aggregator, interval string, tr Trade) {
	closed, cur := a.Add(tr.Timestamp, tr.Price, tr.Quantity)
	if closed != nil {
		e.emit(Event{Type: "candle", Data: CandleData{Interval: interval, Candle: *closed}})
	}
	e.emit(Event{Type: "candle", Data: CandleData{Interval: interval, Candle: cur}})
}

// emit sends an event, dropping it if no consumer keeps up (never blocks Run).
func (e *Engine) emit(ev Event) {
	select {
	case e.out <- ev:
	default:
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/engine/ -v`
Expected: all PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/engine/engine.go internal/engine/engine_test.go
git commit -m "Add single-goroutine matching engine with event stream"
```

---

### Task 6: WebSocket hub and connection handling

Broadcasts engine events to all connected browsers. Also drains the engine's
event channel and fans out to every connection.

**Files:**
- Create: `internal/server/hub.go`
- Create: `internal/server/websocket.go`
- Modify: `go.mod` (add websocket dep)

**Interfaces:**
- Consumes: `engine.Engine`, `engine.Event` (Task 5).
- Produces:
  - `type Hub struct{ ... }`
  - `func NewHub() *Hub`
  - `func (h *Hub) Register(c *conn)` / `func (h *Hub) Unregister(c *conn)`
  - `func (h *Hub) Broadcast(ev engine.Event)` — marshals to `{type,data}` JSON, sends to all.
  - `func (h *Hub) Pump(eng *engine.Engine)` — goroutine: reads `eng.Events()` and broadcasts.
  - `func ServeWS(h *Hub, eng *engine.Engine) http.HandlerFunc` — upgrades and registers; sends an initial snapshot.

- [ ] **Step 1: Add the websocket dependency**

Run:
```bash
go get nhooyr.io/websocket@v1.8.11
```
Expected: `go.mod`/`go.sum` updated.

- [ ] **Step 2: Write hub.go**

```go
package server

import (
	"encoding/json"
	"sync"

	"matchingengine/internal/engine"
)

// wsMessage is the envelope sent to clients.
type wsMessage struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// conn is one browser connection with a buffered outbound queue.
type conn struct {
	send chan []byte
}

// Hub fans out engine events to all connected clients.
type Hub struct {
	mu    sync.RWMutex
	conns map[*conn]struct{}
}

// NewHub creates an empty hub.
func NewHub() *Hub {
	return &Hub{conns: make(map[*conn]struct{})}
}

// Register adds a connection.
func (h *Hub) Register(c *conn) {
	h.mu.Lock()
	h.conns[c] = struct{}{}
	h.mu.Unlock()
}

// Unregister removes a connection and closes its queue.
func (h *Hub) Unregister(c *conn) {
	h.mu.Lock()
	if _, ok := h.conns[c]; ok {
		delete(h.conns, c)
		close(c.send)
	}
	h.mu.Unlock()
}

// Broadcast marshals an event and queues it for every client.
func (h *Hub) Broadcast(ev engine.Event) {
	b, err := json.Marshal(wsMessage{Type: ev.Type, Data: ev.Data})
	if err != nil {
		return
	}
	h.mu.RLock()
	for c := range h.conns {
		select {
		case c.send <- b:
		default: // drop if slow
		}
	}
	h.mu.RUnlock()
}

// Pump reads engine events and broadcasts them. Run in a goroutine.
func (h *Hub) Pump(eng *engine.Engine) {
	for ev := range eng.Events() {
		h.Broadcast(ev)
	}
}
```

- [ ] **Step 3: Write websocket.go**

```go
package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"matchingengine/internal/engine"
	"nhooyr.io/websocket"
)

const sendBuffer = 256

// ServeWS upgrades an HTTP request to a WebSocket, registers it, sends an
// initial snapshot, and pumps queued messages until the client disconnects.
func ServeWS(h *Hub, eng *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.Close(websocket.StatusInternalError, "closing")

		cn := &conn{send: make(chan []byte, sendBuffer)}
		h.Register(cn)
		defer h.Unregister(cn)

		ctx := r.Context()

		// initial snapshot written directly (before the pump loop) so the page
		// has book + candle history immediately, without competing for the
		// bounded send queue.
		if snap, ok := eng.SnapshotEvent(); ok {
			if b, err := json.Marshal(wsMessage{Type: snap.Type, Data: snap.Data}); err == nil {
				wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := c.Write(wctx, websocket.MessageText, b)
				cancel()
				if err != nil {
					return
				}
			}
		}
		for {
			select {
			case msg, ok := <-cn.send:
				if !ok {
					return
				}
				wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := c.Write(wctx, websocket.MessageText, msg)
				cancel()
				if err != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}
}
```

- [ ] **Step 4: Add SnapshotEvent to the engine**

Modify `internal/engine/engine.go` — add this method (the snapshot must be
produced by the engine goroutine-owned book, so guard with a request channel).
Add an `snapReq chan chan Event` field to `Engine`, initialize it in
`NewEngine` with `snapReq: make(chan chan Event)`, handle it inside `Run`'s
loop by adding a `select`, and expose `SnapshotEvent`.

Replace the `Run` loop body to use `select`:

```go
// Run is the single goroutine that owns all mutable state. Blocking.
func (e *Engine) Run() {
	for {
		select {
		case o, ok := <-e.in:
			if !ok {
				return
			}
			e.process(o)
		case reply := <-e.snapReq:
			bids, asks := e.book.Snapshot(bookDepth)
			reply <- Event{Type: "snapshot", Data: SnapshotData{
				Book:      BookData{Bids: bids, Asks: asks},
				Candles1s: e.sec.Snapshot(),
				Candles1m: e.min.Snapshot(),
			}}
		}
	}
}

// process matches one order and emits events.
func (e *Engine) process(o *Order) {
	e.nextID++
	o.ID = e.nextID
	o.CreatedAt = time.Now().UnixNano()

	trades := e.book.Submit(o)
	for _, tr := range trades {
		e.emit(Event{Type: "trade", Data: TradeData{
			Price: tr.Price, Quantity: tr.Quantity, TS: tr.Timestamp, TakerSide: tr.TakerSide,
		}})
		e.foldCandle(e.sec, "1s", tr)
		e.foldCandle(e.min, "1m", tr)
	}
	bids, asks := e.book.Snapshot(bookDepth)
	e.emit(Event{Type: "book", Data: BookData{Bids: bids, Asks: asks}})
}

// SnapshotEvent asks the engine goroutine for a full initial snapshot
// (current book + candle history for both intervals).
func (e *Engine) SnapshotEvent() (Event, bool) {
	reply := make(chan Event, 1)
	select {
	case e.snapReq <- reply:
		return <-reply, true
	case <-time.After(time.Second):
		return Event{}, false
	}
}
```

Also add the field to the struct and `NewEngine`:
```go
// in Engine struct:
	snapReq chan chan Event
// in NewEngine return literal:
		snapReq: make(chan chan Event),
```
Remove the old standalone `Run` loop body that ranged over `e.in` directly (it's replaced by the select version above).

- [ ] **Step 5: Verify build and engine tests still pass**

Run: `go build ./... && go test ./internal/engine/ -v`
Expected: build clean, all PASS.

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum internal/server/hub.go internal/server/websocket.go internal/engine/engine.go
git commit -m "Add WebSocket hub, connection handling, and engine snapshot"
```

---

### Task 7: HTTP order endpoint and static serving

Accepts user orders, validates them at the boundary, and serves the frontend.

**Files:**
- Create: `internal/server/http.go`
- Test: `internal/server/http_test.go`

**Interfaces:**
- Consumes: `engine.Engine`, `engine.Order`, `engine.Side`, `engine.OrderType`.
- Produces:
  - `type orderRequest struct { Side string `json:"side"`; Type string `json:"type"`; Price int64 `json:"price"`; Quantity int64 `json:"quantity"` }`
  - `func OrderHandler(eng *engine.Engine) http.HandlerFunc` — POST `/api/order`, validates, submits, returns `{"status":"accepted"}` or 400.
  - `func validateOrder(req orderRequest) (*engine.Order, error)` — pure validator.

- [ ] **Step 1: Write the failing tests**

```go
package server

import (
	"testing"

	"matchingengine/internal/engine"
)

func TestValidateRejectsBadQuantity(t *testing.T) {
	_, err := validateOrder(orderRequest{Side: "buy", Type: "limit", Price: 10000, Quantity: 0})
	if err == nil {
		t.Fatal("expected error for zero quantity")
	}
}

func TestValidateRejectsLimitWithoutPrice(t *testing.T) {
	_, err := validateOrder(orderRequest{Side: "buy", Type: "limit", Price: 0, Quantity: 10})
	if err == nil {
		t.Fatal("expected error for limit order without price")
	}
}

func TestValidateRejectsUnknownSide(t *testing.T) {
	_, err := validateOrder(orderRequest{Side: "hodl", Type: "limit", Price: 10000, Quantity: 10})
	if err == nil {
		t.Fatal("expected error for unknown side")
	}
}

func TestValidateAcceptsMarketWithoutPrice(t *testing.T) {
	o, err := validateOrder(orderRequest{Side: "sell", Type: "market", Price: 0, Quantity: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if o.Side != engine.Sell || o.Type != engine.Market || o.Quantity != 10 {
		t.Fatalf("unexpected order %#v", o)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/server/ -run TestValidate -v`
Expected: FAIL (build error, `validateOrder` undefined).

- [ ] **Step 3: Write http.go**

```go
package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"matchingengine/internal/engine"
)

type orderRequest struct {
	Side     string `json:"side"`
	Type     string `json:"type"`
	Price    int64  `json:"price"`
	Quantity int64  `json:"quantity"`
}

// validateOrder turns a request into a clean Order or an error.
func validateOrder(req orderRequest) (*engine.Order, error) {
	side := engine.Side(req.Side)
	if side != engine.Buy && side != engine.Sell {
		return nil, errors.New("invalid side")
	}
	typ := engine.OrderType(req.Type)
	if typ != engine.Limit && typ != engine.Market {
		return nil, errors.New("invalid type")
	}
	if req.Quantity <= 0 {
		return nil, errors.New("quantity must be positive")
	}
	if typ == engine.Limit && req.Price <= 0 {
		return nil, errors.New("limit order requires positive price")
	}
	return &engine.Order{
		Side:     side,
		Type:     typ,
		Price:    req.Price,
		Quantity: req.Quantity,
		Source:   "user",
	}, nil
}

// OrderHandler accepts a user order via POST /api/order.
func OrderHandler(eng *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req orderRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		o, err := validateOrder(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		eng.Submit(o)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "accepted"})
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/server/ -v`
Expected: all PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/server/http.go internal/server/http_test.go
git commit -m "Add HTTP order endpoint with boundary validation"
```

---

### Task 8: Market-maker bot

A goroutine that keeps the book liquid: a fair price that random-walks, two-
sided quoting around it, and occasional market orders to move the last price.

**Files:**
- Create: `internal/market/bot.go`

**Interfaces:**
- Consumes: `engine.Engine`, `engine.Order`, `engine.Side`, `engine.OrderType`.
- Produces:
  - `type Bot struct{ ... }`
  - `func NewBot(eng *engine.Engine, fair int64, seed int64) *Bot`
  - `func (b *Bot) Run()` — blocking loop; call in a goroutine.

Note: uses `math/rand` with an explicit seed for reproducibility. Determinism
is not asserted in tests (the bot is verified manually), but the seed keeps
runs comparable.

- [ ] **Step 1: Write bot.go**

```go
package market

import (
	"math/rand"
	"time"

	"matchingengine/internal/engine"
)

// Bot is a simple market maker around a random-walking fair price.
type Bot struct {
	eng  *engine.Engine
	fair int64
	rng  *rand.Rand
}

// NewBot creates a bot quoting around the given fair price (cents).
func NewBot(eng *engine.Engine, fair int64, seed int64) *Bot {
	return &Bot{eng: eng, fair: fair, rng: rand.New(rand.NewSource(seed))}
}

// Run drives the bot until the process exits. Blocking.
func (b *Bot) Run() {
	for {
		b.step()
		// 200-500ms per tick with jitter
		time.Sleep(time.Duration(200+b.rng.Intn(300)) * time.Millisecond)
	}
}

// step performs one fair-price walk + quoting + occasional aggressive trade.
func (b *Bot) step() {
	// 1. random walk the fair price by +/- 1..3 cents, occasional bigger jump
	move := int64(b.rng.Intn(7) - 3) // -3..+3
	if b.rng.Intn(20) == 0 {
		move *= 5 // occasional larger jump
	}
	b.fair += move
	if b.fair < 100 {
		b.fair = 100 // floor at 1.00 to avoid non-positive prices
	}

	// 2. two-sided quoting: a few levels each side around a 2-5 cent spread
	spread := int64(2 + b.rng.Intn(4))
	for i := int64(0); i < 3; i++ {
		bidPrice := b.fair - spread - i
		askPrice := b.fair + spread + i
		b.eng.Submit(&engine.Order{Side: engine.Buy, Type: engine.Limit, Price: bidPrice, Quantity: b.qty(), Source: "bot"})
		b.eng.Submit(&engine.Order{Side: engine.Sell, Type: engine.Limit, Price: askPrice, Quantity: b.qty(), Source: "bot"})
	}

	// 3. occasionally cross the spread with a market order to print a trade
	if b.rng.Intn(3) == 0 {
		side := engine.Buy
		if b.rng.Intn(2) == 0 {
			side = engine.Sell
		}
		b.eng.Submit(&engine.Order{Side: side, Type: engine.Market, Quantity: b.qty(), Source: "bot"})
	}
}

// qty returns a random order size in [50, 250).
func (b *Bot) qty() int64 {
	return int64(50 + b.rng.Intn(200))
}
```

- [ ] **Step 2: Verify build**

Run: `go build ./...`
Expected: exit 0.

- [ ] **Step 3: Commit**

```bash
git add internal/market/bot.go
git commit -m "Add market-maker bot with random-walk fair price"
```

---

### Task 9: Frontend (page, styles, client logic)

Native HTML/JS using TradingView lightweight-charts via CDN. Connects over
WebSocket, renders the K-line chart (1s/1m toggle), order book, and a trade
feed; submits orders via HTTP.

**Files:**
- Create: `web/index.html`
- Create: `web/style.css`
- Create: `web/app.js`

**Interfaces:**
- Consumes: WebSocket envelope `{type, data}` with types `book`, `trade`,
  `candle` (see Task 5 payload structs); HTTP POST `/api/order`.
- Produces: browser UI only.

- [ ] **Step 1: Write web/index.html**

```html
<!DOCTYPE html>
<html lang="zh-Hant">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>RICE 撮合模擬器</title>
  <link rel="stylesheet" href="/style.css" />
  <script src="https://unpkg.com/lightweight-charts@4.1.3/dist/lightweight-charts.standalone.production.js"></script>
</head>
<body>
  <header>
    <h1>RICE</h1>
    <div id="last-price">--</div>
    <div class="interval-toggle">
      <button data-interval="1s" class="active">1s</button>
      <button data-interval="1m">1m</button>
    </div>
  </header>
  <main>
    <section id="chart-panel">
      <div id="chart"></div>
    </section>
    <aside id="side-panel">
      <div id="orderbook">
        <h2>買賣盤</h2>
        <table>
          <tbody id="asks"></tbody>
          <tr class="spread-row"><td colspan="2" id="spread">--</td></tr>
          <tbody id="bids"></tbody>
        </table>
      </div>
      <form id="order-form">
        <h2>下單</h2>
        <div class="row">
          <label><input type="radio" name="side" value="buy" checked /> 買</label>
          <label><input type="radio" name="side" value="sell" /> 賣</label>
        </div>
        <div class="row">
          <label><input type="radio" name="type" value="limit" checked /> 限價</label>
          <label><input type="radio" name="type" value="market" /> 市價</label>
        </div>
        <div class="row">
          <label>價格 <input type="number" id="price" step="0.01" value="100.00" /></label>
        </div>
        <div class="row">
          <label>數量 <input type="number" id="quantity" value="100" /></label>
        </div>
        <button type="submit">送出</button>
        <div id="order-msg"></div>
      </form>
    </aside>
  </main>
  <script src="/app.js"></script>
</body>
</html>
```

- [ ] **Step 2: Write web/style.css**

```css
* { box-sizing: border-box; }
body { margin: 0; font-family: system-ui, sans-serif; background: #131722; color: #d1d4dc; }
header { display: flex; align-items: center; gap: 16px; padding: 8px 16px; background: #1e222d; }
header h1 { margin: 0; font-size: 20px; }
#last-price { font-size: 22px; font-weight: bold; }
.interval-toggle { margin-left: auto; }
.interval-toggle button { background: #2a2e39; color: #d1d4dc; border: none; padding: 6px 12px; cursor: pointer; }
.interval-toggle button.active { background: #2962ff; }
main { display: flex; height: calc(100vh - 50px); }
#chart-panel { flex: 1; }
#chart { width: 100%; height: 100%; }
#side-panel { width: 280px; padding: 12px; background: #1e222d; overflow-y: auto; }
#orderbook table { width: 100%; border-collapse: collapse; font-variant-numeric: tabular-nums; }
#orderbook td { padding: 2px 6px; }
#asks td:first-child { color: #f23645; }
#bids td:first-child { color: #089981; }
#orderbook td:last-child { text-align: right; color: #d1d4dc; }
.spread-row td { text-align: center; color: #787b86; border-top: 1px solid #2a2e39; border-bottom: 1px solid #2a2e39; }
#order-form { margin-top: 16px; }
#order-form .row { margin: 8px 0; }
#order-form input[type="number"] { width: 100px; background: #2a2e39; color: #d1d4dc; border: 1px solid #363a45; padding: 4px; }
#order-form button { width: 100%; background: #2962ff; color: #fff; border: none; padding: 8px; cursor: pointer; margin-top: 8px; }
#order-msg { margin-top: 8px; font-size: 12px; min-height: 16px; }
h2 { font-size: 14px; margin: 12px 0 6px; }
```

- [ ] **Step 3: Commit page + styles**

```bash
git add web/index.html web/style.css
git commit -m "Add frontend page layout and styles"
```

- [ ] **Step 4: Write web/app.js**

```js
// Price helpers: backend uses integer cents; UI shows decimal.
const toPrice = (cents) => (cents / 100).toFixed(2);
const toCents = (val) => Math.round(parseFloat(val) * 100);

let currentInterval = "1s";

// --- Chart setup ---
const chartEl = document.getElementById("chart");
const chart = LightweightCharts.createChart(chartEl, {
  layout: { background: { color: "#131722" }, textColor: "#d1d4dc" },
  grid: { vertLines: { color: "#1e222d" }, horzLines: { color: "#1e222d" } },
  timeScale: { timeVisible: true, secondsVisible: true },
});
const series = chart.addCandlestickSeries({
  upColor: "#089981", downColor: "#f23645",
  borderVisible: false, wickUpColor: "#089981", wickDownColor: "#f23645",
});
window.addEventListener("resize", () => chart.applyOptions({ width: chartEl.clientWidth, height: chartEl.clientHeight }));

// candle store per interval so toggling redraws from memory
const candles = { "1s": new Map(), "1m": new Map() };

function redraw() {
  const m = candles[currentInterval];
  const data = [...m.values()].sort((a, b) => a.time - b.time);
  series.setData(data);
}

function applyCandle(interval, c) {
  const candle = {
    time: c.time,
    open: c.open / 100, high: c.high / 100, low: c.low / 100, close: c.close / 100,
  };
  candles[interval].set(c.time, candle);
  if (interval === currentInterval) {
    series.update(candle);
  }
}

// --- Order book render ---
function renderBook(book) {
  const asks = document.getElementById("asks");
  const bids = document.getElementById("bids");
  // asks shown worst-to-best top-down so best ask sits next to spread
  asks.innerHTML = book.asks.slice().reverse()
    .map((l) => `<tr><td>${toPrice(l[0])}</td><td>${l[1]}</td></tr>`).join("");
  bids.innerHTML = book.bids
    .map((l) => `<tr><td>${toPrice(l[0])}</td><td>${l[1]}</td></tr>`).join("");
  const bestAsk = book.asks.length ? book.asks[0][0] : null;
  const bestBid = book.bids.length ? book.bids[0][0] : null;
  const spread = (bestAsk != null && bestBid != null) ? toPrice(bestAsk - bestBid) : "--";
  document.getElementById("spread").textContent = `spread ${spread}`;
}

// --- WebSocket ---
function connect() {
  const ws = new WebSocket(`ws://${location.host}/ws`);
  ws.onmessage = (e) => {
    const msg = JSON.parse(e.data);
    if (msg.type === "snapshot") {
      // initial connect: seed both interval stores from history, then redraw
      candles["1s"].clear();
      candles["1m"].clear();
      (msg.data.candles_1s || []).forEach((c) => applyCandle("1s", c));
      (msg.data.candles_1m || []).forEach((c) => applyCandle("1m", c));
      renderBook(msg.data.book);
      redraw();
    } else if (msg.type === "book") {
      renderBook(msg.data);
    } else if (msg.type === "trade") {
      document.getElementById("last-price").textContent = toPrice(msg.data.price);
    } else if (msg.type === "candle") {
      applyCandle(msg.data.interval, msg.data.candle);
    }
  };
  ws.onclose = () => setTimeout(connect, 1000); // auto-reconnect
}
connect();

// --- Interval toggle ---
document.querySelectorAll(".interval-toggle button").forEach((btn) => {
  btn.addEventListener("click", () => {
    document.querySelectorAll(".interval-toggle button").forEach((b) => b.classList.remove("active"));
    btn.classList.add("active");
    currentInterval = btn.dataset.interval;
    redraw();
  });
});

// --- Order submission ---
document.getElementById("order-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const side = document.querySelector('input[name="side"]:checked').value;
  const type = document.querySelector('input[name="type"]:checked').value;
  const quantity = parseInt(document.getElementById("quantity").value, 10);
  const body = { side, type, quantity, price: 0 };
  if (type === "limit") body.price = toCents(document.getElementById("price").value);
  const msgEl = document.getElementById("order-msg");
  try {
    const res = await fetch("/api/order", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
    });
    msgEl.textContent = res.ok ? "已送出" : `錯誤:${await res.text()}`;
    msgEl.style.color = res.ok ? "#089981" : "#f23645";
  } catch (err) {
    msgEl.textContent = `連線錯誤:${err}`;
    msgEl.style.color = "#f23645";
  }
});
```

- [ ] **Step 5: Commit client logic**

```bash
git add web/app.js
git commit -m "Add frontend WebSocket client, chart, order book, and order form"
```

---

### Task 10: Wire everything together + CLAUDE.md

Assemble all components in `main.go`, embed the frontend, start engine, bot,
hub, and HTTP routes. Add `CLAUDE.md`. Verify end-to-end manually.

**Files:**
- Modify: `main.go` (full rewrite)
- Create: `web/embed.go`
- Create: `CLAUDE.md`

**Interfaces:**
- Consumes: everything from Tasks 5-9.
- Produces: a runnable simulator via `go run .`.

- [ ] **Step 1: Create web/embed.go**

```go
package web

import "embed"

// Files holds the embedded frontend assets.
//
//go:embed index.html app.js style.css
var Files embed.FS
```

- [ ] **Step 2: Rewrite main.go**

```go
package main

import (
	"io/fs"
	"log"
	"net/http"

	"matchingengine/internal/engine"
	"matchingengine/internal/market"
	"matchingengine/internal/server"
	"matchingengine/web"
)

const (
	addr        = ":8080"
	initialFair = 10000 // 100.00 in cents
	botSeed     = 42
	chanBuffer  = 1024
)

func main() {
	eng := engine.NewEngine(chanBuffer)
	go eng.Run()

	hub := server.NewHub()
	go hub.Pump(eng)

	bot := market.NewBot(eng, initialFair, botSeed)
	go bot.Run()

	mux := http.NewServeMux()
	mux.Handle("/ws", server.ServeWS(hub, eng))
	mux.Handle("/api/order", server.OrderHandler(eng))

	// serve embedded frontend at /
	static, err := fs.Sub(web.Files, ".")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/", http.FileServer(http.FS(static)))

	log.Printf("matching-engine listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
```

- [ ] **Step 3: Verify full build and all tests**

Run: `go build ./... && go vet ./... && go test ./...`
Expected: build clean, vet clean, all tests PASS.

- [ ] **Step 4: Manual end-to-end verification**

Run: `go run .`
Then open `http://localhost:8080` in a browser. Verify:
- Candlestick chart appears and grows new bars every second.
- Order book shows bids (green) and asks (red) with a spread row.
- Last price updates as trades print.
- Toggling 1s/1m redraws the chart.
- Submitting a limit buy at/above best ask prints a fill (last price updates);
  the order shows "已送出".
- Submitting a market order fills immediately.

If any check fails, fix the relevant module and re-run before committing.

- [ ] **Step 5: Write CLAUDE.md**

```markdown
# CLAUDE.md

Local stock matching-engine simulator. Go backend + native HTML/JS frontend.

## Run

```bash
go run .          # serves http://localhost:8080
go test ./...     # run all tests
```

## Architecture

- **Actor model:** the order book is mutated ONLY by the single engine
  goroutine (`internal/engine/engine.go`, `Run`). Everything else (HTTP
  handler, bot) sends `*Order` via `Engine.Submit`; nothing else touches the
  book. This serializes matching with no locks.
- **Order flow:** user (HTTP POST `/api/order`) and bot both submit orders ->
  engine channel -> `OrderBook.Submit` matches (price then time priority) ->
  trades feed K-line aggregators -> events broadcast over WebSocket -> browser.
- **Frontend** is embedded via `//go:embed` (`web/embed.go`) and served at `/`.

## Conventions

- **Prices are int64 cents** (100.00 = 10000). Never use float for price/qty
  math. The frontend divides by 100 for display.
- **Validation lives at the boundary** (`internal/server/http.go`
  `validateOrder`). The engine assumes clean orders.
- **Code comments in English.**
- **Single instrument** `RICE`. To go multi-symbol later, make the engine hold
  `map[string]*OrderBook`.

## Packages

- `internal/engine` — types, order book matching, engine goroutine, events.
- `internal/kline` — OHLCV aggregator (1s, 1m).
- `internal/market` — market-maker bot (random-walk fair price).
- `internal/server` — WebSocket hub + HTTP order endpoint.
- `web` — embedded frontend.

## Design docs

- Spec: `docs/superpowers/specs/2026-06-17-matching-engine-design.md`
- Plan: `docs/superpowers/plans/2026-06-17-matching-engine.md`
```

- [ ] **Step 6: Commit**

```bash
git add main.go web/embed.go CLAUDE.md
git commit -m "Wire components together, embed frontend, add CLAUDE.md"
```

---

## Done

All tasks complete. The simulator runs with `go run .` on `http://localhost:8080`.
