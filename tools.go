//go:build tools

// Mantém golang.org/x/mobile no go.mod (o gomobile bind precisa dele).
package tools

import _ "golang.org/x/mobile/bind"
