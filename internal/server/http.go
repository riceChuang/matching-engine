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
