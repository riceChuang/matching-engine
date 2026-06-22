# matching-engine

A local stock matching-engine simulator. A Go backend runs a price/time-priority
order book driven by an actor-model engine, while a market-maker bot keeps the
book alive. A native HTML/JS frontend (embedded in the binary) renders a live
candlestick chart, order book, and order-entry panel over WebSocket.

Single instrument: **RICE**.

## Quick start

```bash
go run .          # serves http://localhost:8080
go test ./...     # run all tests
```

Open <http://localhost:8080> and you will see a live chart with the bot trading.
Submit your own orders from the panel and watch them match in real time.

## How it works

```
  Browser (HTTP POST /api/order)        Market-maker bot
            │                                  │
            └──────────► Engine.Submit ◄───────┘
                              │
                       e.in channel (buffered queue)
                              │
                ┌─────────────▼──────────────┐
                │  Engine.Run() goroutine     │  ← the only writer of the book
                │  match → trades → K-lines   │
                └─────────────┬──────────────┘
                              │ events
                       e.out channel
                              │
                   Hub.Broadcast → every browser WebSocket
```

**Actor model.** The order book is mutated *only* by the single engine
goroutine (`internal/engine/engine.go`, `Run`). Every other producer — the HTTP
handler and the bot — sends a `*Order` through `Engine.Submit`; nothing else
touches the book. This serializes matching with no locks and guarantees a
deterministic price-then-time priority.

**Order flow.** A user order (HTTP `POST /api/order`) and a bot order both land
on the engine channel → `OrderBook.Submit` matches (price priority, then time
priority, trades occur at the maker price) → trades feed the K-line aggregators
→ events are broadcast over WebSocket → the browser updates.

**Frontend.** The `web/` directory is embedded via `//go:embed`
(`web/embed.go`) and served at `/`, so the single Go binary ships the whole UI.

## API

| Method | Path          | Purpose                                              |
|--------|---------------|------------------------------------------------------|
| `POST` | `/api/order`  | Submit an order. Body: `{side, type, price, quantity}` |
| `GET`  | `/ws`         | WebSocket stream of `snapshot` / `trade` / `book` / `candle` events |
| `GET`  | `/`           | Embedded frontend                                    |

Example:

```bash
curl -X POST http://localhost:8080/api/order \
  -H 'Content-Type: application/json' \
  -d '{"side":"buy","type":"limit","price":10050,"quantity":100}'
# {"status":"accepted"}
```

### WebSocket events

Every message is `{ "type": ..., "data": ... }`:

| type       | When                          | Frontend use                          |
|------------|-------------------------------|---------------------------------------|
| `snapshot` | once, on connect              | initial book + K-line history         |
| `trade`    | per fill                      | latest traded price                   |
| `book`     | after each processed order    | redraw bids/asks                      |
| `candle`   | per fill (`1s` and `1m`)      | update the current candle             |

## Conventions

- **Prices are `int64` cents** (100.00 → `10000`). Never use floats for
  price/quantity math; the frontend divides by 100 for display.
- **Validation lives at the boundary** (`internal/server/http.go`,
  `validateOrder`). The engine assumes clean orders.
- IDs and timestamps are stamped inside the engine goroutine at the moment of
  serialization, not by the caller — so ordering is fair.
- Code comments are in English.

## Layout

| Package / dir       | Responsibility                                            |
|---------------------|-----------------------------------------------------------|
| `internal/engine`   | Domain types, order book matching, engine goroutine, events |
| `internal/kline`    | OHLCV aggregator (1s, 1m) with history buffer             |
| `internal/market`   | Market-maker bot (random-walk fair price)                |
| `internal/server`   | WebSocket hub + HTTP order endpoint                      |
| `web`               | Embedded frontend (chart, order book, order form)        |
| `main.go`           | Wires components together and starts the server          |

To go multi-symbol later, make the engine hold a `map[string]*OrderBook`.

## Docs

- Repo walkthrough: `docs/repo-walkthrough.md`
- Design spec: `docs/superpowers/specs/2026-06-17-matching-engine-design.md`
- Implementation plan: `docs/superpowers/plans/2026-06-17-matching-engine.md`
