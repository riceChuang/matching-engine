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
	b.Submit(mkLimit(1, Sell, 10010, 100))          // resting ask (maker)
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

func TestSellLimitCrossesBid(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Buy, 10010, 100))            // resting bid (maker)
	trades := b.Submit(mkLimit(2, Sell, 10000, 100)) // aggressive sell (taker)
	if len(trades) != 1 {
		t.Fatalf("expected 1 trade, got %d", len(trades))
	}
	if trades[0].Price != 10010 {
		t.Fatalf("expected trade at maker price 10010, got %d", trades[0].Price)
	}
	if trades[0].Quantity != 100 {
		t.Fatalf("expected qty 100, got %d", trades[0].Quantity)
	}
	if trades[0].TakerSide != Sell {
		t.Fatalf("expected taker side sell, got %s", trades[0].TakerSide)
	}
	if _, ok := b.BestBid(); ok {
		t.Fatalf("expected bid side empty after full fill")
	}
}

func TestMarketSellSweepsMultipleLevels(t *testing.T) {
	b := NewOrderBook()
	b.Submit(mkLimit(1, Buy, 10050, 200))
	b.Submit(mkLimit(2, Buy, 10049, 400))
	trades := b.Submit(mkMarket(3, Sell, 500))
	if len(trades) != 2 {
		t.Fatalf("expected 2 trades, got %d (%#v)", len(trades), trades)
	}
	if trades[0].Price != 10050 || trades[0].Quantity != 200 {
		t.Fatalf("trade0 wrong: %#v", trades[0]) // best bid first (highest price)
	}
	if trades[1].Price != 10049 || trades[1].Quantity != 300 {
		t.Fatalf("trade1 wrong: %#v", trades[1])
	}
	bid, _ := b.BestBid()
	if bid != 10049 {
		t.Fatalf("expected best bid 10049, got %d", bid)
	}
	bids, _ := b.Snapshot(10)
	if bids[0][1] != 100 {
		t.Fatalf("expected 100 left at 10049, got %d", bids[0][1])
	}
}
