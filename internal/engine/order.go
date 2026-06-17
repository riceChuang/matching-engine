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
