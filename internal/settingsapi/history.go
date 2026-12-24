package settingsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// historyCursor is a revision's position in the history of every group: the last row's.
type historyCursor struct {
	At       time.Time `json:"at"`
	Group    string    `json:"group"`
	Revision int64     `json:"revision"`
}

// groupName reports whether s may be a group's name (guild_settings' own check), at most 64 long.
func groupName(s string) bool {
	return s != "" && len(s) <= 64 && !strings.ContainsFunc(s, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
	})
}

// revisions answers GET /history: a page of the groups' revisions, newest first.
func (a *API) revisions(r *http.Request) (History, error) {
	f, err := parseHistory(r)
	if err != nil {
		return History{}, err
	}
	limit := f.Limit
	f.Limit++ // one more tells whether a next page exists
	rows, err := a.history.History(r.Context(), f)
	if err != nil {
		return History{}, fmt.Errorf("list settings revisions: %w", err)
	}
	out := History{Items: make([]HistoryEntry, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		last := &rows[limit-1]
		out.Next = webapi.Cursor(historyCursor{At: last.At, Group: last.Group, Revision: last.Version})
	}
	h := a.historyText(r)
	var ids []snowflake.ID
	for i := range rows {
		c := &rows[i]
		e, err := h.entry(c)
		if err != nil {
			return History{}, err
		}
		if c.ActorID != 0 {
			e.By = c.ActorID.String()
			if !slices.Contains(ids, c.ActorID) {
				ids = append(ids, c.ActorID)
			}
		}
		out.Items = append(out.Items, e)
	}
	out.People = a.people.Resolve(r.Context(), ids, nil)
	return out, nil
}

// parseHistory reads GET /history's parameters.
func parseHistory(r *http.Request) (settings.HistoryFilter, error) {
	f := settings.HistoryFilter{Except: []string{accessGroup}}
	if err := webapi.Params(r, "group", "user", "from", "to", "before", "limit"); err != nil {
		return f, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q := r.URL.Query()
	for _, name := range []string{"group", "user", "from", "to", "before"} {
		if len(q[name]) > 1 {
			return f, badParam(name)
		}
	}
	if q.Has("group") {
		if f.Group = q.Get("group"); !groupName(f.Group) {
			return f, badParam("group")
		}
	}
	if q.Has("user") {
		id, err := snowflake.Parse(q.Get("user"))
		if err != nil || id == 0 {
			return f, badParam("user")
		}
		f.Actor = id
	}
	if err := parseRange(q, &f); err != nil {
		return f, err
	}
	if q.Has("before") {
		var c historyCursor
		if err := webapi.DecodeCursor(q.Get("before"), &c); err != nil {
			return f, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		if !groupName(c.Group) {
			return f, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadCursor}
		}
		f.Before = &settings.Position{At: c.At, Group: c.Group, Version: c.Revision}
	}
	var err error
	f.Limit, err = webapi.Limit(r)
	return f, err //nolint:wrapcheck // a *webapi.Error for the viewer
}

// parseRange reads from and to, RFC 3339 times, into f; from must be before to.
func parseRange(q url.Values, f *settings.HistoryFilter) error {
	for _, p := range []struct {
		name string
		to   **time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if !q.Has(p.name) {
			continue
		}
		t, err := time.Parse(time.RFC3339, q.Get(p.name))
		if err != nil {
			return badParam(p.name)
		}
		*p.to = &t
	}
	if f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadRange()}
	}
	return nil
}

// badParam is 400 bad_request naming the parameter.
func badParam(name string) error {
	return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam(name)}
}

// historyText words revisions for one viewer, describing each group once.
type historyText struct {
	a      *API
	p      settings.Printer
	names  settings.Names
	groups map[string]*historyGroup
}

// historyGroup is a group as its revisions are worded: zero for one the bot no longer has.
type historyGroup struct {
	title    string
	fields   []settings.FieldInfo
	defaults map[string]json.RawMessage
}

func (a *API) historyText(r *http.Request) *historyText {
	return &historyText{
		a: a, p: a.locales.ForRequest(r), names: a.names(a.channelView(webapi.ViewerOf(r))),
		groups: map[string]*historyGroup{},
	}
}

func (h *historyText) group(name string) (*historyGroup, error) {
	if g, ok := h.groups[name]; ok {
		return g, nil
	}
	out := &historyGroup{title: name}
	if i := slices.IndexFunc(h.a.groups, func(g Editor) bool { return g.Name() == name }); i >= 0 {
		g := h.a.groups[i]
		defaults, err := g.Defaults()
		if err != nil {
			return nil, fmt.Errorf("defaults of settings group %s: %w", name, err)
		}
		*out = historyGroup{title: h.p.Text(g.Title()), fields: g.Fields(), defaults: defaults}
	}
	h.groups[name] = out
	return out, nil
}

// entry is revision c with what it changed: nothing for a group's first one, which replaced none.
func (h *historyText) entry(c *settings.GroupChange) (HistoryEntry, error) {
	g, err := h.group(c.Group)
	if err != nil {
		return HistoryEntry{}, err
	}
	out := HistoryEntry{Group: c.Group, Title: g.title, Revision: c.Version, At: c.At, Via: c.Via, Changes: []SettingChange{}, Unreadable: c.Unreadable}
	if c.Before == nil {
		return out, nil
	}
	changed := changedKeys(g.fields, c.Before, c.After)
	for i := range g.fields {
		if f := &g.fields[i]; slices.Contains(changed, f.Key) {
			out.Changes = append(out.Changes, h.change(f, g.defaults[f.Key], c))
		}
	}
	for _, key := range goneKeys(g.fields, c.Before, c.After) {
		if b, inB := c.Before[key]; !inB || !bytes.Equal(b, c.After[key]) {
			out.Changes = append(out.Changes, h.change(&settings.FieldInfo{Key: key}, nil, c))
		}
	}
	return out, nil
}

// goneKeys are the documents' keys no field has, sorted.
func goneKeys(fields []settings.FieldInfo, docs ...map[string]json.RawMessage) []string {
	var out []string
	for _, doc := range docs {
		for key := range doc {
			if !slices.ContainsFunc(fields, func(f settings.FieldInfo) bool { return f.Key == key }) {
				out = append(out, key)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// change words what c did to f, a setting of the group or (without a kind) a key it no longer has.
// def is the setting's default, which a document without it follows.
func (h *historyText) change(f *settings.FieldInfo, def json.RawMessage, c *settings.GroupChange) SettingChange {
	out := SettingChange{Key: f.Key, Label: f.Key}
	if f.Kind != "" {
		out.Label = h.p.Text(f.Label)
	}
	before, inB := c.Before[f.Key]
	after, inA := c.After[f.Key]
	if !inB {
		before = def
	}
	if !inA {
		after = def
	}
	out.Before.Default, out.After.Default = !inB && def != nil, !inA && def != nil
	named := h.telling(f, before, after)
	out.Before.Text, out.After.Text = named.value(f, before), named.value(f, after)
	if isArray(before) || isArray(after) {
		// By ID: two channels or roles may have one name.
		bare := h.with(func(settings.Kind, snowflake.ID) (string, bool) { return "", false })
		b, a := bare.value(f, before), bare.value(f, after)
		gone, came := without(out.Before.Text, b, a), without(out.After.Text, a, b)
		// Entries only reordered have none to show: both lists stay whole.
		if len(gone)+len(came) > 0 {
			out.Entries, out.Before.Text, out.After.Text = true, gone, came
		}
	}
	return out
}

// with is h naming roles and channels by names.
func (h *historyText) with(names settings.Names) *historyText {
	out := *h
	out.names = names
	return &out
}

// telling is h with the ID added to a name that several roles or channels in f's values share.
func (h *historyText) telling(f *settings.FieldInfo, values ...json.RawMessage) *historyText {
	first, shared := map[string]snowflake.ID{}, map[string]bool{}
	seen := h.with(func(kind settings.Kind, id snowflake.ID) (string, bool) {
		n, ok := h.names(kind, id)
		if other, had := first[n]; ok && had && other != id {
			shared[n] = true
		} else if ok {
			first[n] = id
		}
		return n, ok
	})
	for _, v := range values {
		seen.value(f, v)
	}
	if len(shared) == 0 {
		return h
	}
	return h.with(func(kind settings.Kind, id snowflake.ID) (string, bool) {
		n, ok := h.names(kind, id)
		if shared[n] {
			n = h.p.Text(msgValueNamed(n, id.String()))
		}
		return n, ok
	})
}

func isArray(v json.RawMessage) bool { return bytes.HasPrefix(bytes.TrimSpace(v), []byte("[")) }

// without is the text of the entries list has and other lacks, each of other's taking one; text is
// list as shown.
func without(text, list, other []string) []string {
	left := map[string]int{}
	for _, s := range other {
		left[s]++
	}
	out := []string{}
	for i, s := range list {
		if left[s] > 0 {
			left[s]--
			continue
		}
		out = append(out, text[i])
	}
	return out
}

// value is a stored value of f as text: a list's entries, else one text, [] when it isn't set. A
// value that doesn't read as f's kind (written for an older version of the setting) shows as it is.
func (h *historyText) value(f *settings.FieldInfo, value json.RawMessage) []string {
	switch f.Kind {
	case settings.KindRecords:
		return h.records(f, value)
	case "":
		return h.plain(value)
	default:
	}
	text, err := settings.FormatText(*f, value)
	if err != nil {
		return h.plain(value)
	}
	if text == "" {
		if f.UnsetOff {
			return []string{h.p.Text(msgValueOff())}
		}
		return []string{}
	}
	switch f.Kind {
	case settings.KindBool:
		return []string{h.onOff(text == "true")}
	case settings.KindEnum:
		// FormatText only passes one of the choices.
		i := slices.IndexFunc(f.Choices, func(c settings.Choice) bool { return c.Value == text })
		return []string{h.p.Text(f.Choices[i].Label)}
	case settings.KindChannel, settings.KindRole:
		return []string{h.name(f.Kind, text)}
	case settings.KindChannels, settings.KindRoles, settings.KindNames:
		out := strings.Split(text, ",")
		for i := range out {
			out[i] = h.name(f.Kind, out[i])
		}
		return out
	default:
		return []string{text}
	}
}

func (h *historyText) onOff(on bool) string {
	if on {
		return h.p.Text(msgValueOn())
	}
	return h.p.Text(msgValueOff())
}

// name is a role's or channel's name, its ID when the viewer can't see it or it is gone.
func (h *historyText) name(kind settings.Kind, text string) string {
	if id, err := snowflake.Parse(text); err == nil {
		if n, ok := h.names(kind, id); ok {
			return n
		}
	}
	return text
}

// records words each record as its set parts by label, those its setting no longer has by key.
func (h *historyText) records(f *settings.FieldInfo, value json.RawMessage) []string {
	var recs []map[string]json.RawMessage
	if json.Unmarshal(value, &recs) != nil {
		return h.plain(value)
	}
	out := make([]string, len(recs))
	for n, rec := range recs {
		var parts []string
		part := func(label string, text []string) {
			if len(text) > 0 {
				parts = append(parts, h.p.Text(msgValuePart(label, h.join(text))))
			}
		}
		for i := range f.Items {
			if v, ok := rec[f.Items[i].Key]; ok {
				part(h.p.Text(f.Items[i].Label), h.value(&f.Items[i], v))
			}
		}
		for _, key := range goneKeys(f.Items, rec) {
			part(key, h.plain(rec[key]))
		}
		out[n] = h.join(parts)
	}
	return out
}

func (h *historyText) join(parts []string) string {
	return strings.Join(parts, h.p.Text(msgSepParts()))
}

// plain is a JSON value without a setting to describe it: an array's entries, else one text; an
// object's members as records shows them.
func (h *historyText) plain(value json.RawMessage) []string {
	if len(value) == 0 {
		return []string{} // the document didn't hold it
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(value))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return []string{string(value)}
	}
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	out := []string{}
	for _, e := range list {
		if s := h.plainText(e); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (h *historyText) plainText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case bool:
		return h.onOff(v)
	case []any:
		parts := make([]string, len(v))
		for i := range v {
			parts[i] = h.plainText(v[i])
		}
		return h.join(parts)
	case map[string]any:
		var parts []string
		for _, key := range slices.Sorted(maps.Keys(v)) {
			parts = append(parts, h.p.Text(msgValuePart(key, h.plainText(v[key]))))
		}
		return h.join(parts)
	default:
		return fmt.Sprint(v) // a string or a json.Number
	}
}

// revision answers GET /groups/{group}/revisions/{revision}.
func (a *API) revision(r *http.Request) (Revision, error) {
	notFound := &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	i := slices.IndexFunc(a.groups, func(g Editor) bool { return g.Name() == r.PathValue("group") })
	n, err := strconv.ParseInt(r.PathValue("revision"), 10, 32)
	if i < 0 || err != nil || n < 1 {
		return Revision{}, notFound
	}
	g := a.groups[i]
	found, err := g.History(r.Context(), n+1, 1)
	if err != nil {
		return Revision{}, fmt.Errorf("read revision %d of settings group %s: %w", n, g.Name(), err)
	}
	if len(found) == 0 || found[0].Version != n {
		return Revision{}, notFound
	}
	doc, fields := found[0].After, g.Fields()
	added, err := upgradedKeys(r.Context(), g, n)
	if err != nil {
		return Revision{}, err
	}
	out := Revision{Revision: n, Values: map[string]jsontext.Value{}, Lost: goneKeys(fields, doc)}
	for i := range fields {
		value, stored := doc[fields[i].Key]
		if !stored {
			if added[fields[i].Key] {
				out.Lost = append(out.Lost, fields[i].Key)
			}
			continue
		}
		if v, ok := formValue(&fields[i], value); ok {
			out.Values[fields[i].Key] = v
			out.Lost = append(out.Lost, goneParts(&fields[i], value)...)
		} else {
			out.Lost = append(out.Lost, fields[i].Key)
		}
	}
	slices.Sort(out.Lost)
	if out.Lost == nil {
		out.Lost = []string{}
	}
	return out, nil
}

// upgradedKeys are the keys an upgrade brought into g after revision n (a setting moved from another
// group): a revision before it says nothing of them, so restoring it leaves them as they are.
func upgradedKeys(ctx context.Context, g Editor, n int64) (map[string]bool, error) {
	const page = 100
	out := map[string]bool{}
	for before := int64(0); ; {
		changes, err := g.History(ctx, before, page)
		if err != nil {
			return nil, fmt.Errorf("read revisions of settings group %s after %d: %w", g.Name(), n, err)
		}
		for i := range changes {
			c := &changes[i]
			if c.Version <= n {
				return out, nil
			}
			if c.Via != settings.ViaUpgrade {
				continue
			}
			for key := range c.After {
				if _, had := c.Before[key]; !had {
					out[key] = true
				}
			}
		}
		if len(changes) < page {
			return out, nil
		}
		before = changes[len(changes)-1].Version
	}
}

// goneParts are the parts value's entries hold that f, a list setting, no longer has: "key.part".
func goneParts(f *settings.FieldInfo, value json.RawMessage) []string {
	var recs []map[string]json.RawMessage
	if f.Kind != settings.KindRecords || json.Unmarshal(value, &recs) != nil {
		return nil
	}
	out := goneKeys(f.Items, recs...)
	for i := range out {
		out[i] = f.Key + "." + out[i]
	}
	return out
}

// formValue is an old value as f's input can hold it: in its canonical form when it is valid (a
// record written before one of its fields existed gets that field's zero value), as it is when it
// isn't but has the kind's JSON shape, so that saving it names what is wrong; false for any other.
func formValue(f *settings.FieldInfo, value json.RawMessage) (json.RawMessage, bool) {
	if text, err := settings.FormatText(*f, value); err == nil {
		v, perr := settings.ParseText(*f, text)
		if perr == nil {
			return v, true
		}
		return value, true
	}
	return value, holds(f, value)
}

// holds reports whether value has the JSON shape of f's kind (Kind's constants).
func holds(f *settings.FieldInfo, value json.RawMessage) bool {
	as := func(v any) bool { return json.Unmarshal(value, v) == nil }
	null := bytes.Equal(bytes.TrimSpace(value), []byte("null"))
	switch f.Kind {
	case settings.KindBool:
		return !null && as(new(bool))
	case settings.KindInt:
		return !null && as(new(int64))
	case settings.KindDuration, settings.KindString, settings.KindEnum:
		return !null && as(new(string))
	case settings.KindChannel, settings.KindRole:
		return as(new(*string))
	case settings.KindChannels, settings.KindRoles, settings.KindNames:
		return as(new([]string))
	case settings.KindRecords:
		return !null && holdsRecords(f.Items, value)
	default:
		return false
	}
}

// holdsRecords reports whether value is a list of records whose fields have their kinds' shapes.
func holdsRecords(items []settings.FieldInfo, value json.RawMessage) bool {
	var recs []map[string]json.RawMessage
	if json.Unmarshal(value, &recs) != nil {
		return false
	}
	for _, rec := range recs {
		for i := range items {
			if v, ok := rec[items[i].Key]; ok && !holds(&items[i], v) {
				return false
			}
		}
	}
	return true
}
