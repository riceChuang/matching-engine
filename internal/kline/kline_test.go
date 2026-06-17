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

func TestHistoryCapAt300(t *testing.T) {
	a := NewAggregator(1)
	// Feed 305 distinct 1-second buckets: timestamps 1*sec .. 305*sec.
	// After the 305th trade, 304 candles have closed; the ring keeps the
	// newest 300 closed candles, so buckets 1..4 are dropped (oldest first).
	for i := int64(1); i <= 305; i++ {
		a.Add(i*sec, 10000, 10)
	}
	snap := a.Snapshot()
	// 300 closed (buckets 5..304) + 1 in-progress (bucket 305) = 301
	if len(snap) != 301 {
		t.Fatalf("expected 301 candles (300 closed + current), got %d", len(snap))
	}
	if snap[0].Time != 5 {
		t.Fatalf("expected oldest retained candle Time==5 (buckets 1..4 dropped), got %d", snap[0].Time)
	}
	if snap[len(snap)-1].Time != 305 {
		t.Fatalf("expected newest candle Time==305, got %d", snap[len(snap)-1].Time)
	}
	// ordering must be strictly increasing
	for i := 1; i < len(snap); i++ {
		if snap[i].Time <= snap[i-1].Time {
			t.Fatalf("snapshot not strictly increasing at %d: %d <= %d", i, snap[i].Time, snap[i-1].Time)
		}
	}
}
