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
