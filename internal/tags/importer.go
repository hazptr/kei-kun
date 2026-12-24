package tags

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/tags/carltags"
	"github.com/hazptr/kei-kun/internal/tags/internal/queries"
)

// File is the import shape (docs/tags.md#import), which /tags export writes too, so an export
// imports back unchanged.
type File struct {
	// Version is fileVersion in an export. In a file without one, only the first five placeholders
	// are read as such: a body with a later one is flagged for review, so text written before it
	// existed, or for another bot, is still sent as written.
	// A file of fileVersion names every body that needs review itself (FileTag.ReviewNotes).
	Version int       `json:"version,omitempty"`
	Tags    []FileTag `json:"tags"`
}

// fileVersion is the File version whose bodies know every placeholder (placeholders.go).
const fileVersion = 2

// FileTag is one tag of a File. Content may be empty with an Embed. OwnerID 0 takes the import's
// owner; Uses 0 and CreatedAt nil start fresh; no AllowedRoles is everyone, DeleteCall false keeps
// calls (Options). ReviewNotes say why the body needs review (an export carries them, so it
// imports back unchanged); a body with template syntax needs it anyway.
type FileTag struct {
	Name         string         `json:"name"`
	Content      string         `json:"content"`
	Embed        *Embed         `json:"embed,omitempty"`
	Aliases      []string       `json:"aliases,omitempty"`
	OwnerID      snowflake.ID   `json:"owner_id,omitzero"`
	Uses         int64          `json:"uses,omitempty"`
	CreatedAt    *time.Time     `json:"created_at,omitempty"`
	AllowedRoles []snowflake.ID `json:"allowed_roles,omitempty"`
	DeleteCall   bool           `json:"delete_call,omitempty"`
	ReviewNotes  []string       `json:"review_notes,omitempty"`
	// Translated names what an adapter turned into kei-kun's features (the Carl idioms); not in
	// the file.
	Translated []string `json:"-"`
}

// ReadFile reads data in format into a File, with the adapter's warnings. A kei file refuses
// unknown members.
func ReadFile(data []byte, format string) (File, []string, error) {
	if format == FormatAuto {
		format = DetectFormat(data)
	}
	switch format {
	case FormatKei:
		var f File
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			return File{}, nil, fmt.Errorf("read tags file: %w", err)
		}
		if f.Version < 0 || f.Version > fileVersion {
			return File{}, nil, fmt.Errorf("read tags file: unknown version %d", f.Version)
		}
		return f, nil, nil
	case FormatCarl:
		ts, warnings, err := carltags.Parse(data)
		if err != nil {
			return File{}, nil, err //nolint:wrapcheck // carl names the export
		}
		// Its notes name every block that needs review; what was translated is this version's.
		f := File{Version: fileVersion, Tags: make([]FileTag, len(ts))}
		for i := range ts {
			t := &ts[i]
			f.Tags[i] = FileTag{
				Name: t.Name, Content: t.Content, Embed: fromCarl(t.Embed), OwnerID: t.OwnerID, Uses: t.Uses,
				CreatedAt: t.CreatedAt, AllowedRoles: t.AllowedRoles, DeleteCall: t.DeleteCall, ReviewNotes: t.Review,
				Translated: t.Translated,
			}
		}
		return f, warnings, nil
	}
	return File{}, nil, fmt.Errorf("unknown format %q (formats: %s, %s, %s)", format, FormatAuto, FormatKei, FormatCarl)
}

// DetectFormat is data's format: carl for a Carl dashboard snapshot (a top-level endpoints) or
// tags body (guild_roles), kei for anything else (an export; a file that doesn't read fails
// there).
func DetectFormat(data []byte) string {
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) == nil {
		if _, ok := top["endpoints"]; ok {
			return FormatCarl
		}
		if _, ok := top["guild_roles"]; ok {
			return FormatCarl
		}
	}
	return FormatKei
}

// fromCarl is Carl's embed as a tag's; nil for none.
func fromCarl(e *carltags.Embed) *Embed {
	if e == nil {
		return nil
	}
	out := &reply.Embed{Title: e.Title, Description: e.Description, URL: e.URL, Color: e.Color}
	for _, f := range e.Fields {
		out.Fields = append(out.Fields, reply.EmbedField{Name: f.Name, Value: f.Value, Inline: f.Inline})
	}
	if e.Author != nil {
		out.Author = &reply.EmbedAuthor{Name: e.Author.Name, URL: e.Author.URL, IconURL: e.Author.IconURL}
	}
	if e.Footer != nil {
		out.Footer = &reply.EmbedFooter{Text: e.Footer.Text, IconURL: e.Footer.IconURL}
	}
	if e.Image != nil {
		out.Image = &reply.EmbedImage{URL: e.Image.URL}
	}
	if e.Thumbnail != nil {
		out.Thumbnail = &reply.EmbedImage{URL: e.Thumbnail.URL}
	}
	return out
}

// exportJSON is rows as a File, by primary name, indented, with <, > and & as written.
func exportJSON(rows []stored) ([]byte, error) {
	f := File{Version: fileVersion, Tags: make([]FileTag, len(rows))}
	for i := range rows {
		t := &rows[i]
		created := t.CreatedAt
		f.Tags[i] = FileTag{
			Name: t.Name, Content: t.Content, Embed: t.Embed, Aliases: t.Aliases, OwnerID: t.OwnerID, Uses: t.Uses,
			CreatedAt: &created, AllowedRoles: t.AllowedRoles, DeleteCall: t.DeleteCall, ReviewNotes: t.ReviewNotes,
		}
		if t.Review && len(t.ReviewNotes) == 0 { // flagged before the notes existed
			f.Tags[i].ReviewNotes = []string{noteTemplates}
		}
	}
	slices.SortFunc(f.Tags, func(a, b FileTag) int { return cmp.Compare(a.Name, b.Name) })
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f); err != nil {
		return nil, fmt.Errorf("encode tags: %w", err)
	}
	return b.Bytes(), nil
}

// templateBlock is text in braces on one line.
var templateBlock = regexp.MustCompile(`\{[^{}\n]+\}`)

// noteTemplates is the review note of a body with template syntax and no other note.
const noteTemplates = "template syntax"

// usesTemplates reports whether b's text or embed holds a brace block once the first five
// placeholders are taken out (so a block around one, "{if({args}):…}", counts): the old bot's
// TagScript, or a later placeholder, which is stored as written and flagged for review.
func usesTemplates(b Body) bool {
	if templateBlock.MatchString(withoutFirst(b.Content)) {
		return true
	}
	for _, s := range b.Embed.Texts() {
		if templateBlock.MatchString(withoutFirst(s)) {
			return true
		}
	}
	return false
}

// reviewNotes are why ft's body b needs review: the file's notes, or noteTemplates when b uses
// template syntax and the file, of an older version, names none; none when it doesn't need it. A
// file of fileVersion says itself what needs review, so an export imports back as it was.
func reviewNotes(ft *FileTag, b Body, version int) []string {
	if len(ft.ReviewNotes) > 0 {
		return slices.Clone(ft.ReviewNotes)
	}
	if version < fileVersion && usesTemplates(b) {
		return []string{noteTemplates}
	}
	return nil
}

// ImportOptions change what Import does.
type ImportOptions struct {
	DryRun  bool         // write nothing: the report says what would happen
	Replace bool         // a tag whose body, embed, options or review flag differ gets the file's
	Owner   snowflake.ID // the owner of tags the file names none for
}

// Import actions, a report line's verb.
const (
	ActCreated   = "created"
	ActUnchanged = "unchanged"
	ActReplaced  = "replaced"
	ActConflict  = "conflict" // the body, embed or options differ (without Replace), or the name is another tag's alias
	ActSkipped   = "skipped"  // invalid (options included), a duplicate in the file, no owner, or past the tag limit
	ActAlias     = "alias"    // an alias added to a tag
	ActNoAlias   = "alias skipped"
)

// ReportLine is what Import did, or would do, with one tag or alias.
type ReportLine struct {
	Action string
	Name   string
	Detail string // why, for a conflict or a skip; reviewDiffers for a replacement of the flag alone
	Review bool   // the body needs review (TagScript kept as written): flagged
	// Translated names what the adapter turned into kei-kun's features; Notes why the body
	// needs review.
	Translated []string
	Notes      []string
}

// Report is an import's outcome, line by line in file order.
type Report struct {
	Lines []ReportLine
}

// Count is how many lines have action.
func (r *Report) Count(action string) int {
	n := 0
	for _, l := range r.Lines {
		if l.Action == action {
			n++
		}
	}
	return n
}

// errDryRun rolls a dry run's transaction back.
var errDryRun = errors.New("dry run")

// Import writes f's tags for guild in one transaction (rolled back for a dry run), by the
// store's rules: a tag whose primary name is free is created with the aliases that are free; a
// tag stored under that primary name with the same body, options and review flag is left alone,
// its missing aliases added; one that differs in one of them is a conflict, or replaced with
// Replace; a name that is another
// tag's alias is a conflict. So a second run of the same file writes nothing. A body with
// TagScript is stored as written with review set. It holds the server's tag lock (lockState),
// so the tag limit holds against the bot's changes. Anything written moves the tag version, so
// a running bot reloads within 30 s.
func Import(ctx context.Context, pool *pgxpool.Pool, guild snowflake.ID, f *File, o ImportOptions) (Report, error) {
	var rep Report
	err := db.InTx(ctx, pool, func(tx pgx.Tx) error {
		rep = Report{}
		if err := lockState(ctx, tx, guild); err != nil {
			return err
		}
		wrote, err := importTx(ctx, tx, guild, f, o, &rep)
		switch {
		case err != nil:
			return err
		case o.DryRun:
			return errDryRun
		case wrote:
			return bump(ctx, tx, guild)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errDryRun) {
		return Report{}, fmt.Errorf("import tags: %w", err)
	}
	return rep, nil
}

// importer is one import's state: what is stored (by the fold of each name), what the file
// named so far, and what it wrote.
type importer struct {
	q       db.DBTX
	guild   snowflake.ID
	o       ImportOptions
	owners  map[string]*stored // a stored name's fold: its tag
	seen    map[string]bool    // folds of the file's names so far
	count   int                // tags stored
	version int                // the file's (File.Version)
	wrote   bool
	rep     *Report
}

// importTx is Import's work on q; wrote reports whether it changed anything.
func importTx(ctx context.Context, q db.DBTX, guild snowflake.ID, f *File, o ImportOptions, rep *Report) (bool, error) {
	existing, err := allTags(ctx, q, guild)
	if err != nil {
		return false, err
	}
	im := &importer{version: f.Version, q: q, guild: guild, o: o, owners: map[string]*stored{}, seen: map[string]bool{}, count: len(existing), rep: rep}
	for i := range existing {
		for _, fold := range existing[i].Folds {
			im.owners[fold] = &existing[i]
		}
	}
	for i := range f.Tags {
		if err := im.tag(ctx, &f.Tags[i]); err != nil {
			return false, err
		}
	}
	return im.wrote, nil
}

// tag imports ft and reports it, then its aliases when it is stored.
func (im *importer) tag(ctx context.Context, ft *FileTag) error {
	name := cleanName(ft.Name)
	line := ReportLine{Name: name, Translated: ft.Translated}
	refusal := nameRefusal(name)
	var body Body
	if !refused(refusal) {
		body, refusal = cleanBody(Body{Content: ft.Content, Embed: ft.Embed})
	}
	if !refused(refusal) {
		line.Notes = reviewNotes(ft, body, im.version)
		line.Review = len(line.Notes) > 0
	}
	var opts Options
	if !refused(refusal) {
		opts, refusal = cleanOptions(Options{AllowedRoles: ft.AllowedRoles, DeleteCall: ft.DeleteCall}, im.guild)
	}
	if refused(refusal) {
		line.Action, line.Detail = ActSkipped, refusal.English()
		im.rep.Lines = append(im.rep.Lines, line)
		return nil
	}
	aliases := fileAliases(ft.Aliases)
	folds, err := im.folds(ctx, name, aliases)
	if err != nil {
		return err
	}
	if im.seen[folds[0]] {
		line.Action, line.Detail = ActSkipped, "named twice in the file"
		im.rep.Lines = append(im.rep.Lines, line)
		return nil
	}
	im.seen[folds[0]] = true
	id, err := im.store(ctx, ft, name, body, opts, folds, &line)
	if err != nil {
		return err
	}
	im.rep.Lines = append(im.rep.Lines, line)
	if id == 0 {
		return nil
	}
	return im.aliases(ctx, id, name, aliases, folds[1:])
}

// fileAlias is an alias as a file names it: cleaned, with why it can't be one.
type fileAlias struct {
	name    string
	refusal core.Msg
}

// fileAliases cleans and checks raw, in order.
func fileAliases(raw []string) []fileAlias {
	out := make([]fileAlias, len(raw))
	for i, r := range raw {
		n := cleanName(r)
		out[i] = fileAlias{name: n, refusal: nameRefusal(n)}
	}
	return out
}

// folds is SQL's lower() of name, then of each alias ("" for a refused one, which never
// reaches the database: a NUL in it would fail the whole import).
func (im *importer) folds(ctx context.Context, name string, aliases []fileAlias) ([]string, error) {
	valid := []string{name}
	for _, a := range aliases {
		if !refused(a.refusal) {
			valid = append(valid, a.name)
		}
	}
	got, err := sqlFolds(ctx, im.q, valid)
	if err != nil {
		return nil, err
	}
	folds := make([]string, 1+len(aliases))
	folds[0], got = got[0], got[1:]
	for i, a := range aliases {
		if !refused(a.refusal) {
			folds[i+1], got = got[0], got[1:]
		}
	}
	return folds, nil
}

// store creates, leaves or replaces the tag named by folds[0] and says which in line; the ID is
// that of the tag stored under the name now, 0 when the file's tag isn't (a conflict, a skip).
func (im *importer) store(ctx context.Context, ft *FileTag, name string, b Body, opts Options, folds []string,
	line *ReportLine,
) (int64, error) {
	cur, ok := im.owners[folds[0]]
	diff := ""
	if ok {
		diff = differs(cur, b, opts, line.Review)
	}
	switch {
	case ok && cur.Folds[0] != folds[0]:
		line.Action, line.Detail = ActConflict, "an alias of "+cur.Name
	case ok && diff == "":
		line.Action = ActUnchanged
		return cur.ID, nil
	case ok && !im.o.Replace:
		line.Action, line.Detail = ActConflict, diff
	case ok:
		if _, err := updateTag(ctx, im.q, im.guild, cur.ID, b, opts, 0, line.Review, line.Notes); err != nil {
			return 0, err
		}
		line.Action, im.wrote = ActReplaced, true
		if diff == reviewDiffers {
			line.Detail = diff
		}
		return cur.ID, nil
	default:
		id, err := createImported(ctx, im.q, im.guild, ft, name, b, opts, im.o, im.count, line)
		if err != nil || id == 0 {
			return 0, err
		}
		im.count++
		im.wrote = true
		im.owners[folds[0]] = &stored{ID: id, Name: name, Folds: folds[:1], Content: b.Content, Embed: b.Embed, Options: opts}
		return id, nil
	}
	return 0, nil
}

// reviewDiffers: the same tag, flagged for review in one place only.
const reviewDiffers = "review differs"

// differs says what of a stored tag differs from the file's body b, options opts and review flag:
// the first of the body, the embed, the options and the flag that does; "" when none do.
func differs(cur *stored, b Body, opts Options, review bool) string {
	switch {
	case cur.Content != b.Content:
		return "body differs"
	case !equalEmbed(cur.Embed, b.Embed):
		return "embed differs"
	case !cur.equal(opts):
		return "options differ"
	case cur.Review != review:
		return reviewDiffers
	}
	return ""
}

// createImported creates ft as name with content and options opts, unless it has no owner or
// the server is at the tag limit (count tags now); line says which. The ID is 0 when nothing was
// created.
func createImported(ctx context.Context, q db.DBTX, guild snowflake.ID, ft *FileTag, name string, b Body,
	opts Options, o ImportOptions, count int, line *ReportLine,
) (int64, error) {
	owner := cmp.Or(ft.OwnerID, o.Owner)
	switch {
	case owner == 0:
		line.Action, line.Detail = ActSkipped, "no owner: pass --owner"
		return 0, nil
	case count >= MaxTags:
		line.Action, line.Detail = ActSkipped, fmt.Sprintf("tag limit (%d) reached", MaxTags)
		return 0, nil
	}
	id, err := insertTag(ctx, q, guild, &newTag{
		Name: name, Body: b, OwnerID: owner, Uses: max(ft.Uses, 0), CreatedAt: ft.CreatedAt, Review: line.Review,
		ReviewNotes: line.Notes, Options: opts,
	})
	if err != nil {
		return 0, err
	}
	line.Action = ActCreated
	return id, nil
}

// aliases gives tag id (primary name name) the aliases that are free and valid, up to
// MaxAliases, and reports each one added or skipped; folds are theirs, in order.
func (im *importer) aliases(ctx context.Context, id int64, name string, aliases []fileAlias, folds []string) error {
	have, err := countAliases(ctx, im.q, im.guild, id)
	if err != nil {
		return err
	}
	for j, a := range aliases {
		fold := folds[j]
		line := ReportLine{Action: ActNoAlias, Name: a.name}
		switch cur, ok := im.owners[fold]; {
		case refused(a.refusal):
			line.Detail = a.refusal.English()
		case ok && cur.ID == id:
			continue // already this tag's
		case ok:
			line.Detail = "taken by " + cur.Name
		case im.seen[fold]:
			line.Detail = "named twice in the file"
		case have >= MaxAliases:
			line.Detail = fmt.Sprintf("alias limit (%d) reached", MaxAliases)
		default:
			if err := insertName(ctx, im.q, im.guild, id, a.name, false, 0); err != nil {
				return err
			}
			have++
			im.wrote = true
			im.owners[fold] = &stored{ID: id, Name: name, Folds: []string{fold}}
			im.seen[fold] = true
			line.Action, line.Detail = ActAlias, name
		}
		im.rep.Lines = append(im.rep.Lines, line)
	}
	return nil
}

// sqlFolds is SQL's lower() of each name (cleaned and valid), in order: the comparison the
// schema's unique index makes.
func sqlFolds(ctx context.Context, q db.DBTX, names []string) ([]string, error) {
	folds, err := queries.New().Folds(ctx, q, names)
	if err != nil {
		return nil, fmt.Errorf("fold names: %w", err)
	}
	return folds, nil
}
