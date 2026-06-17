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
