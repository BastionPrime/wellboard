// Package v0 embeds the public method allowlist.
package v0

import _ "embed"

//go:embed methods.json
var Catalog []byte
