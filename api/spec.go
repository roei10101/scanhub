// Package apispec embeds the OpenAPI description of the HTTP API.
package apispec

import _ "embed"

// OpenAPI is the OpenAPI 3.1 document for the API, in YAML.
//
//go:embed openapi.yaml
var OpenAPI []byte
