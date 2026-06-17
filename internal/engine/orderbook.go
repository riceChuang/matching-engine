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
