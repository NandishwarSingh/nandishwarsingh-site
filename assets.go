// Package site embeds the templates, stylesheets and site data that the
// build (cmd/build) reads from disk, so services deployed without the
// repository (cmd/blog) render pages that look and hash exactly the same,
// and cmd/ask answers from the same facts the pages show.
package site

import "embed"

//go:embed templates/*.html templates/*.css content/site.json content/linux.json
var Files embed.FS
