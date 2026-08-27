// Package migrations embeds the goose SQL migrations so they can be applied
// programmatically (integration tests, tooling) without the goose CLI.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
