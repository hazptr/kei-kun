// Package antispam calls each of its accessors. Fields, methods, struct literal keys and locals
// of the same names aren't references.
package antispam

import (
	"time"

	"example.com/bot/internal/core"
)

func msgHelper() core.Msg { return msgExpired() }

type holder struct{ msgPing int }

func (holder) msgRefused() {}

func shadows() int {
	h := holder{msgPing: 1}
	h.msgRefused()
	msgRange := h.msgPing
	return msgRange
}

func messages() []core.Msg {
	return []core.Msg{
		msgHelper(),
		msgDupTitle(3),
		msgPing(1.5),
		msgRange("x", 1, 2, 3),
		msgReason("ban", "spam"),
		msgNested("one", 2),
		msgAlertTitle("Spam", 2000),
		msgRefused("x"),
		msgWarned("1"),
		msgCommandPing(),
		msgWarnedCount(2, "1"),
		msgSlow(2458, time.Hour),
	}
}
