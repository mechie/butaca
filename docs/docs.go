// Package docs embeds the documentation the binary serves: the schema
// guide, for the MCP server's schema tool.
package docs

import _ "embed"

// Schema is docs/schema.md.
//
//go:embed schema.md
var Schema string
