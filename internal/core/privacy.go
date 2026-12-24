package core

// Privacy is what one part of the bot does with members' data, for the public privacy page
// (ADR 0036). Each package holding such data declares its own beside its code, from its settings in
// force; the page shows what is true now. Its text is read by members who aren't technical.
type Privacy struct {
	Reads []Msg  // what it reads of members, kept or not
	Keeps []Kept // what it stores, a line of the page's table each
	Seen  []Msg  // who sees it besides staff, and what is sent elsewhere
}

// Kept is one thing stored about members.
type Kept struct {
	// Tables hold it, in the database. Every table with members' data is in some Kept, which a test
	// over the schema checks; one table may be in several.
	Tables    []string
	What, Why Msg
	Until     Msg // when it is deleted; zero: when a member asks, and Staff and Public never
	// ByFeature is what only the running feature deletes: while it doesn't run, nothing is.
	ByFeature bool
	// Idle is that the settings in force store nothing new: listed only while Tables hold some.
	Idle  bool
	Staff bool // about the server's staff, apart from what is kept about members
	// Public is a copy of what is public elsewhere: deleting a member's data leaves it.
	Public bool
}
