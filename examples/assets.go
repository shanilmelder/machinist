package examples

import "embed"

// Files contains the configuration and starter factory installed by machinist
// init, and the pipeline recipes the web app offers.
//
//go:embed config.yaml runner.yaml all:factory pipelines
var Files embed.FS
