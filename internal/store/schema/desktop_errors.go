// Package schema exposes SQL for databases that run outside the billing stores.
package schema

import _ "embed"

//go:embed desktop_errors.sql
var DesktopErrors string
