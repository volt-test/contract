// Package schema embeds the JSON Schemas of the engine's result document and
// progress stream; each function returns a fresh copy the caller may modify.
package schema

import (
	"bytes"
	_ "embed"
)

var (
	//go:embed result.schema.json
	result []byte

	//go:embed progress.schema.json
	progress []byte
)

// Result returns result.schema.json, the schema of the result document.
func Result() []byte { return bytes.Clone(result) }

// Progress returns progress.schema.json, the schema of one progress-stream line.
func Progress() []byte { return bytes.Clone(progress) }
