// Package locales holds the message catalogs (ADR 0007 §5): the manifest locales.json and one
// <tag>/<namespace>.json per locale and namespace, read by internal/i18n.
package locales

import "embed"

// FS is the catalogs.
//
//go:embed locales.json */*.json
var FS embed.FS
