package core

// Msg is user-facing text (ADR 0007 §3): a message ID, its named arguments and its English
// pattern, the text when no catalog has the ID. Generated accessors build it (cmd/i18ngen, one
// messages_gen.go per package owning a catalog namespace); a printer renders it in a locale.
type Msg struct {
	ID      MsgID // "<namespace>.<key>"
	Args    []Arg
	Pattern string // the English source pattern
}
