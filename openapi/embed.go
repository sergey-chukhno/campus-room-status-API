package openapi

import _ "embed"

// SpecYAML holds the embedded OpenAPI specification compiled directly into the binary.
//
//go:embed openapi.yaml
var SpecYAML []byte
