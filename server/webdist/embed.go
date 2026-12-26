package webdist

import "embed"

// DistFS embeds the compiled Ant Design Pro V6 frontend assets from webdist/dist.
//
//go:embed all:dist
var DistFS embed.FS
