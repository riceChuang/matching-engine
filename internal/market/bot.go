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
