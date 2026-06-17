package web

import "embed"

// Files holds the embedded frontend assets.
//
//go:embed index.html app.js style.css
var Files embed.FS
