// Package migrations embeds the versioned SQL migrations so the binary can run them without the source tree.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
