package antispam

// The Anti-spam section's API (ADR 0021, amended 2026-12-22): paths and wire types. tygo turns this
// file into web/src/api/gen/antispam.ts (tygo.yaml); it holds only types and constants that go on
// the wire.

// The section's routes, under /api/m/antispam.
const (
	// PathNotice is what the honeypot notice's preview needs besides the settings (GET: Notice).
	PathNotice = "/notice"
	// PathNoticePicture is the notice's own picture (GET: image/png).
	PathNoticePicture = "/notice/picture"
)

// CountMark stands for the number in Notice.Counter.
const CountMark = "{n}"

// Notice is the honeypot notice's texts where the settings give none, in the server's language as
// the bot posts them, and the bans counted.
type Notice struct {
	Heading string `json:"heading"`
	// TextBan and TextSoftban are the default text for each honeypot action.
	TextBan     string `json:"textBan"`
	TextSoftban string `json:"textSoftban"`
	// Counter is the counter's label, CountMark in place of the number.
	Counter string `json:"counter"`
	// Alt is the picture's alternative text.
	Alt string `json:"alt"`
	// Bans is the honeypot's bans now, without the starting count.
	Bans int64 `json:"bans"`
}
