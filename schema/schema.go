// Package schema embeds rcs-app.schema.json, the single source of truth for
// rcs-app.yaml shared by studio and @dana-team/sdk.
package schema

import _ "embed"

// JSON is the JSON Schema (draft 2020-12) of rcs-app.yaml.
//
//go:embed rcs-app.schema.json
var JSON []byte
