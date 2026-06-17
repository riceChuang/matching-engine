package main

import (
	"io/fs"
	"log"
	"net/http"

	"matchingengine/internal/engine"
	"matchingengine/internal/market"
	"matchingengine/internal/server"
	"matchingengine/web"
)

const (
	addr        = ":8080"
	initialFair = 10000 // 100.00 in cents
	botSeed     = 42
	chanBuffer  = 1024
)

func main() {
	eng := engine.NewEngine(chanBuffer)
	go eng.Run()

	hub := server.NewHub()
	go hub.Pump(eng)

	bot := market.NewBot(eng, initialFair, botSeed)
	go bot.Run()

	mux := http.NewServeMux()
	mux.Handle("/ws", server.ServeWS(hub, eng))
	mux.Handle("/api/order", server.OrderHandler(eng))

	// serve embedded frontend at /
	static, err := fs.Sub(web.Files, ".")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/", http.FileServer(http.FS(static)))

	log.Printf("matching-engine listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
