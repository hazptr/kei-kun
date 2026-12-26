// Package internal holds the source of the API's wire types (every api.go), whose comments are the help of
// the CLI's commands (internal/apicli).
package internal

import "embed"

// APIFiles are the api.go files, by their path below internal/.
//
//go:embed */api.go */*/api.go
var APIFiles embed.FS
