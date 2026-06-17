# CLAUDE.md

Local stock matching-engine simulator. Go backend + native HTML/JS frontend.

## Run

```bash
go run .          # serves http://localhost:8080
go test ./...     # run all tests
```

## Architecture

- **Actor model:** the order book is mutated ONLY by the single engine
  goroutine (`internal/engine/engine.go`, `Run`). Everything else (HTTP
  handler, bot) sends `*Order` via `Engine.Submit`; nothing else touches the
  book. This serializes matching with no locks.
- **Order flow:** user (HTTP POST `/api/order`) and bot both submit orders ->
  engine channel -> `OrderBook.Submit` matches (price then time priority) ->
  trades feed K-line aggregators -> events broadcast over WebSocket -> browser.
- **Frontend** is embedded via `//go:embed` (`web/embed.go`) and served at `/`.

## Conventions

- **Prices are int64 cents** (100.00 = 10000). Never use float for price/qty
  math. The frontend divides by 100 for display.
- **Validation lives at the boundary** (`internal/server/http.go`
  `validateOrder`). The engine assumes clean orders.
- **Code comments in English.**
- **Single instrument** `RICE`. To go multi-symbol later, make the engine hold
  `map[string]*OrderBook`.

## Packages

- `internal/engine` — types, order book matching, engine goroutine, events.
- `internal/kline` — OHLCV aggregator (1s, 1m).
- `internal/market` — market-maker bot (random-walk fair price).
- `internal/server` — WebSocket hub + HTTP order endpoint.
- `web` — embedded frontend.

## Design docs

- Spec: `docs/superpowers/specs/2026-06-17-matching-engine-design.md`
- Plan: `docs/superpowers/plans/2026-06-17-matching-engine.md`
