// Package other uses a shared accessor under another name.
package other

import (
	tr "example.com/bot/internal/i18n"
)

var _ = tr.MsgQuoted("x")
