package extstatus

import (
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// How a support hint and an auto response tell of an update: its title over its text.

// Title is the line above an update's text; names are the extensions it is told for, made safe by the caller.
func Title(names string) core.Msg { return msgTitle(names) }

// Text is u as told, through text: the short answer, then a line with its link and its date.
func (u *Update) Text(text func(core.Msg) string) string {
	return u.Short + "\n" + text(msgLink(u.URL, discordfmt.Date(u.At)))
}
