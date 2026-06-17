package kline

// Candle is an OHLCV bar. Time is the bucket start in unix seconds.
type Candle struct {
	Time   int64 `json:"time"`
	Open   int64 `json:"open"`
	High   int64 `json:"high"`
	Low    int64 `json:"low"`
	Close  int64 `json:"close"`
	Volume int64 `json:"volume"`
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
