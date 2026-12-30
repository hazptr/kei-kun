package core

import "github.com/disgoorg/disgo/events"

// Message is a guild message passing through the chain.
type Message struct {
	Event *events.GuildMessageCreate
	// Claimed names the module that claimed the message; "" if none has.
	Claimed string
	// ClaimedText reports that the claim is of the message's text alone (ClaimText): what is attached is still open.
	ClaimedText bool
}

// ClaimedWhole reports whether a step claimed all of m, not its text alone.
func (m *Message) ClaimedWhole() bool { return m.Claimed != "" && !m.ClaimedText }

// Verdict is a chain step's decision about a message.
type Verdict int

const (
	// Pass leaves the message to later steps. A detection in shadow mode passes: shadow mode
	// never claims or drops.
	Pass Verdict = iota
	// Claim marks the message answered; later steps still run and see Claimed. The first
	// claim wins.
	Claim
	// ClaimText is Claim for a step that answered the message's text and nothing more: later steps
	// see ClaimedText too.
	ClaimText
	// Drop marks the message spam; the chain stops.
	Drop
)

// String names the verdict for logs.
func (v Verdict) String() string {
	switch v {
	case Pass:
		return "pass"
	case Claim:
		return "claim"
	case ClaimText:
		return "claim text"
	case Drop:
		return "drop"
	default:
		return "unknown"
	}
}
