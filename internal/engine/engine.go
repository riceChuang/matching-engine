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
	snapReq chan chan Event
	nextID  uint64
}

// NewEngine creates an engine with the given channel buffer sizes.
func NewEngine(bufferSize int) *Engine {
	return &Engine{
		book:    NewOrderBook(),
		sec:     kline.NewAggregator(1),
		min:     kline.NewAggregator(60),
		in:      make(chan *Order, bufferSize),
		out:     make(chan Event, bufferSize),
		snapReq: make(chan chan Event),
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
