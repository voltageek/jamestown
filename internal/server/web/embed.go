package web

import "embed"

// Assets embeds the frontend HTML, CSS, and JS files into the jamestown binary.
//
//go:embed index.html dashboard.html style.css app.js dashboard.js
var Assets embed.FS
