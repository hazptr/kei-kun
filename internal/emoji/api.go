package emoji

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/pickers"
)

// The Emoji section's API (ADR 0022 §7): paths and wire types. tygo turns this file into
// web/src/api/gen/emoji.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/emoji.
const (
	// PathEmoji is the server's emoji (GET: List) and an add of a resolved candidate (POST,
	// JSON AddEmoji, answered 201 with Added).
	PathEmoji = "/emoji"
	// PathResolve is POST ResolveText: the candidates /emoji add would see (Resolved); nothing is
	// downloaded.
	PathResolve = "/emoji/resolve"
	// PathUpload is POST, multipart: an image file ("file") under a name ("name"), answered 201
	// with Added.
	PathUpload = "/emoji/upload"
	// PathSearch is GET ?q=&page=&period=: a page of 7TV results (SearchResults); with q empty,
	// the hot list for period (absent: DefaultPeriod). A period with a q is refused.
	PathSearch = "/emoji/search"
	// PathPreview is GET /emoji/preview/{source}/{id}: a 7TV or BTTV emote's smallest image,
	// through the bot (the dashboard's CSP takes no other image host).
	PathPreview = "/emoji/preview"
	// PathEmojiID is one emoji ({id}), under emoji.manage: GET answers Emoji; PATCH (EditEmoji) renames it or
	// changes its roles, answered with the Emoji as it is now, also when nothing changed.
	PathEmojiID = "/emoji/{id}"
	// PathDelete is POST DeleteEmoji: up to MaxDelete emoji deleted one after another, answered
	// 200 with DeleteResults.
	PathDelete = "/emoji/delete"
	// PathRoles is GET: the roles an emoji's roles may add (Roles).
	PathRoles = "/emoji/roles"
	// PathSuggestions is GET: the emoji members suggested (Suggestions).
	PathSuggestions = "/suggestions"
	// PathSuggestion is DELETE /suggestions/{id}: one declined (Declined), 404 once it is gone or its
	// member replaced it.
	PathSuggestion = "/suggestions/{id}"
	// PathDecline is POST DeclineSuggestions: several declined at once, answered with DeclinedMany.
	PathDecline = "/suggestions/decline"
	// PathSuggestionImage is GET: its image, through the bot. {hash} is Suggestion.Hash: browsers keep
	// what an address answered.
	PathSuggestionImage = "/suggestions/{id}/image/{hash}"
	// PathSuggestionAdd is POST AddWinner: a suggestion of the last vote added to the server, answered 200 with
	// Added.
	PathSuggestionAdd = "/suggestions/{id}/add"
	// PathVotes is POST StartVote: a vote on waiting suggestions, answered 200 with Vote.
	PathVotes = "/votes"
	// PathVoteStop is POST: a vote ended now, also when it had ended (VoteStopped); 404 once its poll is gone.
	PathVoteStop = "/votes/{id}/stop"
)

// The error codes the section adds to webapi's.
const (
	// CodeRefused is an add the rules refuse (a name in use, no free slot, an image Discord
	// refused, the adds rate-limited: RefusedData), 409, its message the refusal.
	CodeRefused = "refused"
	// CodeBusy is every add slot in use, or another rename, roles change or delete running, 503:
	// try again in a moment.
	CodeBusy = "busy"
	// CodePaused is GET /emoji with no list read yet, or an edit, while Discord's rate limit on
	// the server's emoji pauses the module's writes, 503, its data RefusedData; apart from the
	// viewer's own rate_limited.
	CodePaused = "paused"
	// CodeSourceUnavailable is 7TV or BTTV failing (7TV: backing off), 503.
	CodeSourceUnavailable = "source_unavailable"
	// CodeSourceBusy is 7TV's search budget at its reserve, 503: search paused until its reset.
	CodeSourceBusy = "source_busy"
	// CodeSourceOff is a source switched off in the emoji settings, 409.
	CodeSourceOff = "source_off"
)

// AddEmoji's sources, a ResolvedEmoji's Source.
const (
	// SourceDiscord is a custom emoji: Ref is "<a|s>:<id>:<name>".
	SourceDiscord = "discord"
	// Source7TV is a 7TV emote: Ref is its ID.
	Source7TV = "7tv"
	// SourceBTTV is a BetterTTV emote: Ref is its ID; a name is required.
	SourceBTTV = "bttv"
)

// Limits shared with the app's forms.
const (
	// MinName and MaxName bound an emoji name, of letters, digits and _.
	MinName = 2
	MaxName = 32
	// MaxImage is the largest image Discord takes for an emoji, in bytes.
	MaxImage = 256 << 10
	// MaxUploadBody is the upload route's body limit, in bytes: the image and the form around it.
	MaxUploadBody = 300 << 10
	// MaxText is the longest text /emoji add and ResolveText take, in characters: ten emoji
	// tags of a 32-character name and a 20-digit ID with spaces, with room to spare.
	MaxText = 1000
	// MaxQuery is the longest 7TV search text, in characters.
	MaxQuery = 100
	// SearchPageSize is how many 7TV results one search page holds.
	SearchPageSize = 24
	// MaxSearchPage is the last page a search may ask for.
	MaxSearchPage = 100
	// MaxDelete is how many emoji one delete request takes.
	MaxDelete = 25
	// MaxEmojiRoles is how many roles an emoji may be restricted to, unless it already holds
	// more.
	MaxEmojiRoles = 25
	// MaxDecline is how many suggestions one request declines: more than can wait.
	MaxDecline = 200
	// MaxCandidates is how many suggestions a vote takes: a poll's answers.
	MaxCandidates = 10
	// UseDays is how many days List.Uses covers, today's included, and how long an emoji is new.
	UseDays = 30
	// DefaultWinners is how many winners a vote adds by itself unless staff pick another number.
	DefaultWinners = 1
	// DefaultVoteDays is how long a vote runs unless staff pick another of VoteDays.
	DefaultVoteDays = 3
)

type (
	// Period is the type of the constants below, which carry its doc (tygo writes it as their union).
	Period string
	// VoteState is the type of the constants below, which carry its doc.
	VoteState string
)

// VoteState is how far a vote is.
const (
	// VoteStarting is a vote whose poll isn't confirmed.
	VoteStarting VoteState = "starting"
	// VoteRunning is a vote members can take part in.
	VoteRunning VoteState = "running"
	// VoteCounting is one that ended, its votes not final yet.
	VoteCounting VoteState = "counting"
	// VoteOver is one with its result.
	VoteOver VoteState = "over"
)

// Period is a hot list's window: what 7TV ranks an empty search by.
const (
	// PeriodDay is trending today.
	PeriodDay Period = "day"
	// PeriodWeek is trending this week.
	PeriodWeek Period = "week"
	// PeriodMonth is trending this month.
	PeriodMonth Period = "month"
	// PeriodAll is the most added of all time.
	PeriodAll Period = "all"
	// DefaultPeriod is the hot list an empty search without a period shows.
	DefaultPeriod = PeriodWeek
)

// Emoji is one of the server's emoji.
type Emoji struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Animated bool         `json:"animated"`
	// Available is false for an emoji the server lost with its boosts.
	Available bool `json:"available"`
	// Managed is an integration's emoji (a Twitch subscriber emoji): it takes no slot.
	Managed bool `json:"managed"`
	// CreatorID and CreatorName are who added it, when Discord says.
	CreatorID   snowflake.ID `json:"creatorId,omitzero" tstype:",optional"`
	CreatorName string       `json:"creatorName,omitzero" tstype:",optional"`
	// Roles are the roles allowed to use it; empty: everyone.
	Roles []snowflake.ID `json:"roles"`
	// CreatedAt is when it was made, RFC 3339.
	CreatedAt string `json:"createdAt"`
}

// SlotCount is one kind's emoji slots: used and the maximum.
type SlotCount struct {
	Used int `json:"used"`
	Max  int `json:"max"`
}

// List is GET /emoji.
type List struct {
	// Emoji are the server's, by name.
	Emoji []Emoji `json:"emoji"`
	// Uses are how often members used each emoji in the last UseDays days, one use a member and day at most,
	// up to a minute ago; without those nobody used.
	Uses map[snowflake.ID]int64 `json:"uses"`
	// CountedSince is the first day of Uses, YYYY-MM-DD in UTC; absent once all of the days were counted.
	CountedSince string    `json:"countedSince,omitzero" tstype:",optional"`
	Static       SlotCount `json:"static"`
	Animated     SlotCount `json:"animated"`
	// PausedUntil is the end of the adds' rate-limit backoff, RFC 3339; absent when none runs.
	PausedUntil string `json:"pausedUntil,omitzero" tstype:",optional"`
	// CanAdd is whether the viewer holds emoji.add.
	CanAdd bool `json:"canAdd"`
	// CanManage is whether the viewer holds emoji.manage: rename, roles, delete.
	CanManage bool `json:"canManage"`
	// Sources are the sources switched on.
	Sources Sources `json:"sources"`
	// SevenTVDownUntil is the end of 7TV's failure backoff, RFC 3339; absent when none runs.
	SevenTVDownUntil string `json:"sevenTvDownUntil,omitzero" tstype:",optional"`
}

// Sources are the emoji settings' sources.
type Sources struct {
	SevenTV bool `json:"sevenTv"`
	BTTV    bool `json:"bttv"`
}

// ResolveText is POST /emoji/resolve's body: emoji or emoji links, as /emoji add takes them.
type ResolveText struct {
	Text string `json:"text"`
}

// ResolvedEmoji is one emoji the text names.
type ResolvedEmoji struct {
	// Source and Ref are what AddEmoji sends back for it.
	Source string `json:"source"`
	Ref    string `json:"ref"`
	// ID is the custom emoji's or the emote's.
	ID       string `json:"id"`
	Animated bool   `json:"animated"`
	// Name is the default name; "" for a link that has none (a Discord or BTTV link), which needs
	// one.
	Name string `json:"name"`
	// Preview is the emoji's image: on Discord's CDN, or the section's preview route.
	Preview string `json:"preview"`
}

// Resolved is POST /emoji/resolve's answer.
type Resolved struct {
	Candidates []ResolvedEmoji `json:"candidates"`
}

// SearchItem is one 7TV result.
type SearchItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Animated bool   `json:"animated"`
	// Px and Bytes are the rendition an add would take: the largest of at most 256 KiB, else the
	// smallest; Fits is false when none fits.
	Px    int  `json:"px"`
	Bytes int  `json:"bytes"`
	Fits  bool `json:"fits"`
	// Preview is the section's preview route for it.
	Preview string `json:"preview"`
}

// SearchResults is GET /emoji/search's answer.
type SearchResults struct {
	Items []SearchItem `json:"items"`
	Page  int          `json:"page"`
	// Pages is how many pages 7TV has for the query (at most MaxSearchPage are asked for).
	Pages int `json:"pages"`
}

// UploadForm is POST /emoji/upload's form, besides the file.
type UploadForm struct {
	Name string `json:"name"`
}

// AddEmoji is POST /emoji's body: a candidate's source and ref, and the name ("" for its
// default).
type AddEmoji struct {
	Source string `json:"source"`
	Ref    string `json:"ref"`
	Name   string `json:"name"`
}

// Added is an add's answer: the new emoji.
type Added struct {
	Emoji Emoji `json:"emoji"`
}

// RefusedData is a refused add's data: the end of the rate-limit backoff, RFC 3339, when that
// is the refusal.
type RefusedData struct {
	PausedUntil string `json:"pausedUntil,omitzero" tstype:",optional"`
}

// EditEmoji is PATCH /emoji/{id}'s body: exactly one of a new name or the roles allowed to use
// the emoji ([] for everyone); both or neither is refused. Each comes with its base, the name or the
// roles the edit started from: an emoji that has others now is 409 conflict.
type EditEmoji struct {
	Name      *string         `json:"name,omitzero" tstype:"string,optional"`
	BaseName  *string         `json:"baseName,omitzero" tstype:"string,optional"`
	Roles     *[]snowflake.ID `json:"roles,omitzero" tstype:"string[],optional"`
	BaseRoles *[]snowflake.ID `json:"baseRoles,omitzero" tstype:"string[],optional"`
}

// DeleteEmoji is POST /emoji/delete's body: 1 to MaxDelete distinct emoji IDs.
type DeleteEmoji struct {
	IDs []snowflake.ID `json:"ids"`
}

// DeleteResult is one emoji's delete: done, or the refusal's message.
type DeleteResult struct {
	ID   snowflake.ID `json:"id"`
	Done bool         `json:"done" cli:"not all deleted=false"`
	Msg  string       `json:"msg"`
}

// DeleteResults is POST /emoji/delete's answer, one result per ID in the request's order.
type DeleteResults struct {
	Results []DeleteResult `json:"results"`
}

// Roles is GET /emoji/roles: the roles an emoji's roles may add (not @everyone, an
// integration's, a bot's or a subscription role), and the other cached roles an emoji may
// already hold, which keep but can't be added; each highest first.
type Roles struct {
	Roles []pickers.Role `json:"roles"`
	Fixed []pickers.Role `json:"fixed"`
}

// Suggestion is an emoji a member suggested.
type Suggestion struct {
	// ID is this suggestion's: a member's next one has another.
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Animated bool   `json:"animated"`
	// Hash is the image's SHA-256, in hex.
	Hash   string       `json:"hash"`
	UserID snowflake.ID `json:"userId"`
	At     time.Time    `json:"at"`
}

// Suggestions is GET /suggestions: those that wait, oldest first, and the votes.
type Suggestions struct {
	Items []Suggestion `json:"items"`
	// Open is whether members can suggest: a vote channel is set.
	Open bool `json:"open"`
	// Vote is the one that isn't over.
	Vote *Vote `json:"vote,omitzero" tstype:"Vote,optional"`
	// Last is the newest that is over, for 30 days.
	Last *Vote `json:"last,omitzero" tstype:"Vote,optional"`
	// People names the members of all of them, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Vote is a vote on suggestions, a Discord poll.
type Vote struct {
	ID    int64     `json:"id"`
	State VoteState `json:"state"`
	// URL is the poll; "" while it starts and once it was deleted.
	URL    string    `json:"url"`
	EndsAt time.Time `json:"endsAt"`
	// Problem is why the poll can't be read; "" when it can.
	Problem string `json:"problem"`
	// Winners is how many of the first the vote adds to the server by itself once it is over; 0: none.
	Winners int `json:"winners"`
	// Adding is that it is over and may still add some.
	Adding bool `json:"adding"`
	// DeletePoll is that the poll is deleted once the vote is over and adds no more.
	DeletePoll bool `json:"deletePoll"`
	// PollDeleted is that the poll is known to be gone; URL is "" then.
	PollDeleted bool `json:"pollDeleted"`
	// Candidates are its suggestions: once it is over the most votes first, before that as the poll has them.
	Candidates []VoteCandidate `json:"candidates"`
}

// VoteCandidate is a suggestion in a vote.
type VoteCandidate struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Animated bool   `json:"animated"`
	// Hash is the image's SHA-256, in hex.
	Hash string `json:"hash"`
	// UserID is who suggested it; absent once their data was deleted.
	UserID snowflake.ID `json:"userId,omitzero" tstype:",optional"`
	// Votes are 0 until the vote is over.
	Votes int `json:"votes"`
	// Added is that it was added to the server.
	Added bool `json:"added"`
	// Reason is why the vote didn't add it by itself; "" when it did, or wasn't to.
	Reason string `json:"reason"`
}

// StartVote is POST /votes's body: 1 to MaxCandidates distinct waiting suggestions, and 1, 3 or 7 days.
type StartVote struct {
	IDs  []int64 `json:"ids"`
	Days int     `json:"days"`
	// Winners is how many of the first the vote adds to the server by itself, at most as many as IDs; 0, also when
	// absent: none. The default is the command line's and the page's.
	Winners int `json:"winners" default:"1"`
	// DeletePoll deletes the poll once the vote is over and its winners are added.
	DeletePoll bool `json:"deletePoll"`
}

// VoteStopped is a stop's answer.
type VoteStopped struct {
	ID int64 `json:"id"`
}

// AddWinner is POST /suggestions/{id}/add's body: the name, "" for the suggestion's.
type AddWinner struct {
	Name string `json:"name"`
}

// DeclineSuggestions is POST /suggestions/decline's body: 1 to MaxDecline distinct suggestions.
type DeclineSuggestions struct {
	IDs []int64 `json:"ids"`
}

// DeclinedMany are the suggestions a request declined; those it names besides were gone.
type DeclinedMany struct {
	IDs []int64 `json:"ids"`
}

// Declined is a decline's answer: the suggestion that is gone.
type Declined struct {
	ID int64 `json:"id"`
}
