package updates

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/pickers"
)

// The Status updates section's API (ADR 0044): paths and wire types. tygo turns this file into
// web/src/api/gen/updates.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/updates. While the feature is Off only drafts can be written, changed
// and discarded: the rest is 409 feature_off.
const (
	// PathUpdates lists the updates of one state (GET: Updates, ?state=, up by default, ?before= and
	// ?limit=), the one changed last first, and writes a draft (POST: CreateUpdate, answered with the Update). The
	// same request again answers that draft; one with its ID and other fields is 409 already_written (AlreadyWritten).
	PathUpdates = "/updates"
	// PathUpdate is one update ({id}): GET answers Update; PATCH (EditUpdate) changes it, its post too, and
	// answers Update, 409 conflict when it changed since baseUpdatedAt; DELETE discards a draft and answers
	// Discarded.
	PathUpdate = "/updates/{id}"
	// PathPost is POST (PostUpdate): posts a draft, an ended update or one whose post is gone; answered with
	// the Update. One that is up is answered as it is.
	PathPost = "/updates/{id}/post"
	// PathSend is POST: a post that isn't confirmed is looked for, and sent when it isn't there; answered with
	// the Update.
	PathSend = "/updates/{id}/send"
	// PathEnd is POST: ends an update that is up and deletes its post; answered with the Update.
	PathEnd = "/updates/{id}/end"
	// PathExtensions is GET (?q=): Extensions, the listed ones that match q.
	PathExtensions = "/extensions"
	// PathChannels is GET: Channels.
	PathChannels = "/channels"
)

// The limits of an update. MaxPost is the whole post in UTF-16 code units, Discord's limit; the others but
// the counts are in characters.
const (
	MaxPost       = 2000
	MaxTitle      = 100
	MaxShort      = 300
	MaxExtensions = 30
	MaxNames      = 10
	MaxName       = 100
	// MaxShown is how many extensions the post's last line names.
	MaxShown = 3
	// MaxUp and MaxDrafts are how many updates can be up and how many drafts there can be.
	MaxUp     = 50
	MaxDrafts = 50
)

// Codes of a 409.
const (
	// CodeOff: the feature is Off.
	CodeOff = "feature_off"
	// CodeRemoving: the update's old post isn't deleted yet.
	CodeRemoving = "removing"
	// CodeAlreadyWritten: the ID was written before, with other fields.
	CodeAlreadyWritten = "already_written"
)

// AlreadyWritten is what CodeAlreadyWritten carries: the update written before.
type AlreadyWritten struct {
	ID string `json:"id"`
}

// State is what staff made of an update.
type State string

// The states.
const (
	StateDraft State = "draft"
	StateUp    State = "up"
	StateEnded State = "ended"
)

// Status is an update's state with what became of its post.
type Status string

// The statuses.
const (
	StatusDraft Status = "draft"
	StatusUp    Status = "up"
	// StatusNotConfirmed: Discord gave no answer to the post, so it may be there.
	StatusNotConfirmed Status = "not_confirmed"
	// StatusGone: the update is up, its post was deleted in Discord.
	StatusGone Status = "gone"
	// StatusRemoving: the update has ended, its post is still to be deleted.
	StatusRemoving Status = "removing"
	StatusEnded    Status = "ended"
)

// Input is an update's fields.
type Input struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	// Extensions are the packages it is about; the first three are in the post's last line.
	Extensions []string `json:"extensions"`
	// Names are names of what isn't listed.
	Names []string `json:"names"`
	// Short is the short answer, needed with an extension or a name.
	Short string `json:"short"`
	// Publish sends the post to following servers, from an announcement channel.
	Publish bool `json:"publish" default:"true"`
}

// Updates is GET /updates.
type Updates struct {
	Items []Row  `json:"items"`
	Next  string `json:"next"` // the cursor of the following page (?before=); "" on the last
}

// Row is one update of the list.
type Row struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Names are the extensions and the other names it is about.
	Names  []string `json:"names"`
	Status Status   `json:"status"`
	// Unpublished says the post is still to be sent to following servers, Outdated that it doesn't show the
	// last change yet.
	Unpublished bool `json:"unpublished"`
	Outdated    bool `json:"outdated"`
	// UpdatedAt is when it was last written, changed, posted or ended.
	UpdatedAt time.Time `json:"updatedAt"`
}

// CreateUpdate is POST /updates.
type CreateUpdate struct {
	// ID is a UUID the form makes once: the same ID is never written twice.
	ID     string `json:"id" default:"random"`
	Update Input  `json:"update"`
}

// EditUpdate is PATCH /updates/{id}: the fields from now on, and the UpdatedAt the editor started from.
type EditUpdate struct {
	Update        Input     `json:"update"`
	BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
}

// PostUpdate is POST /updates/{id}/post: the UpdatedAt of the update that was read.
type PostUpdate struct {
	BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
}

// Update is GET /updates/{id}, and the answer to every change but Discard.
type Update struct {
	ID    string `json:"id"`
	Input Input  `json:"input"`
	// Extensions are the input's, by name.
	Extensions []Extension `json:"extensions"`
	// ListedNames are those of the input's names that a listed extension has by now.
	ListedNames []string `json:"listedNames"`
	Status      Status   `json:"status" cli:"it may not be there=not_confirmed"`
	Unpublished bool     `json:"unpublished"` // as Row's
	Outdated    bool     `json:"outdated"`    // as Row's
	// News says its post is in an announcement channel, Published that it was sent to following servers, which can't
	// be taken back.
	News      bool `json:"news"`
	Published bool `json:"published"`
	// Problem is what keeps the post from being as it should; "" for nothing.
	Problem string `json:"problem"`
	// URL is the post's link; "" without one that is confirmed.
	URL string `json:"url"`
	// Linked are the other updates whose text links to the post.
	Linked    []Linked      `json:"linked"`
	CreatedAt time.Time     `json:"createdAt"`
	CreatedBy snowflake.ID  `json:"createdBy"`
	EditedAt  *time.Time    `json:"editedAt" tstype:"string | null,required"`
	EditedBy  *snowflake.ID `json:"editedBy" tstype:"string | null,required"`
	PostedAt  *time.Time    `json:"postedAt" tstype:"string | null,required"` // the last time
	EndedAt   *time.Time    `json:"endedAt" tstype:"string | null,required"`  // the last time
	EndedBy   *snowflake.ID `json:"endedBy" tstype:"string | null,required"`
	// UpdatedAt is the update's version: an edit sends it back as baseUpdatedAt, as it came.
	UpdatedAt time.Time `json:"updatedAt"`
	// People names who wrote, changed and ended it, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Linked is an update that links to another's post.
type Linked struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Extension is an extension an update is or may be about.
type Extension struct {
	Pkg  string `json:"pkg"`
	Name string `json:"name"`
	// Lang is its language, "all" for several; "" for none.
	Lang string `json:"lang"`
	// Version is the one every repository lists; "" while they differ.
	Version string `json:"version"`
	Listed  bool   `json:"listed"`
	// Shown is what the post's last line has of it; "" without a version.
	Shown string `json:"shown"`
	// Room is what it takes of the post, in the last line, in UTF-16 code units.
	Room int `json:"room"`
}

// Extensions is GET /extensions.
type Extensions struct {
	Items []Extension `json:"items"`
}

// Discarded is DELETE /updates/{id}.
type Discarded struct {
	ID string `json:"id"`
}

// Channels is GET /channels.
type Channels struct {
	// Channels are the channels the viewer sees, threads aside, by position: what a text may mention.
	Channels []pickers.Channel `json:"channels"`
	// Target is where updates are posted; null without a channel set, or when it is deleted.
	Target *Target `json:"target" tstype:"Target | null,required"`
	// Room is what the title's and the last line's own characters take of a post, extensions aside, in UTF-16
	// code units; Updated is the last line's first word.
	Room    int    `json:"room"`
	Updated string `json:"updated"`
}

// Target is the channel updates are posted in.
type Target struct {
	Name string `json:"name"`
	// News says it is an announcement channel, whose posts can be published.
	News bool `json:"news"`
	// Missing are the permissions the bot lacks there, by their Discord names.
	Missing []string `json:"missing"`
}
