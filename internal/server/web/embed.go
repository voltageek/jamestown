package web

import "embed"

// Assets embeds the frontend HTML, CSS, JS, and brand logo assets into the jamestown binary.
//
//go:embed index.html dashboard.html style.css app.js dashboard.js logo-mark.png logo-transparent.png favicon.png
var Assets embed.FS
