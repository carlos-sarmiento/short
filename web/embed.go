// Package web embeds the built UI (pnpm build writes dist/).
package web

import "embed"

// Dist is the built UI.
//
//go:embed all:dist
var Dist embed.FS
