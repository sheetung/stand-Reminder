package web

import "embed"

//go:embed locales/*.json
var locales embed.FS
