package modlog

import "github.com/hazptr/kei-kun/internal/core"

// CapMessages reads the recorded messages: the Messages section, the member page's messages and
// attachment copies (ADR 0018 §11).
const CapMessages core.CapID = "modlog.messages"

// Capabilities are the module's capabilities.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapMessages, Label: msgCapMessages(), Help: msgCapMessagesHelp(),
		Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}}, Sensitive: true,
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }
