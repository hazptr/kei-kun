package apicli

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Exit statuses.
const (
	exitOK     = 0
	exitFailed = 1 // refused, failed, or no bot running
	exitUsage  = 2 // the command line is wrong; nothing was changed
)

// usageError is a wrong command line.
type usageError struct{ text string }

func (e usageError) Error() string { return e.text }

func usagef(format string, a ...any) error { return usageError{fmt.Sprintf(format, a...)} }

// Run runs the command args name on the running bot and returns the exit status. builtin are the commands
// that aren't the API's, for the errors and the help.
func Run(ctx context.Context, args []string, bot Bot, builtin []string, in io.Reader, out, errOut io.Writer) int {
	c := client{bot: bot, builtin: builtin, in: in, lists: map[string][]thing{}}
	err := c.run(ctx, args)
	if _, werr := io.WriteString(out, c.out.String()); werr != nil && err == nil {
		err = fmt.Errorf("write the answer: %w", werr) // half a file must not look whole
	}
	// The exit status is the result: a failed write there has nowhere to go.
	_, _ = io.WriteString(errOut, c.note)
	if err == nil {
		return exitOK
	}
	_, _ = fmt.Fprintf(errOut, "kei-kun: %s\n", visible(err.Error()))
	if _, ok := errors.AsType[usageError](err); ok {
		return exitUsage
	}
	return exitFailed
}

// client is one run.
type client struct {
	bot     Bot
	builtin []string
	in      io.Reader
	table   Table
	lists   map[string][]thing // what list read, by path
	out     strings.Builder
	note    string // for stderr, beside the answer
}

func (c *client) run(ctx context.Context, args []string) error {
	// The bot asks for the table itself: a member would cost questions to Discord.
	data, err := Bot{Client: c.bot.Client}.Call(ctx, http.MethodGet, PathCommands, nil)
	if errors.Is(err, clisock.ErrNotRunning) {
		return fmt.Errorf("%w; without it: %s", err, strings.Join(c.builtin, ", "))
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &c.table); err != nil {
		return fmt.Errorf("read the commands: %w", err)
	}
	cmd := c.find(args)
	if cmd == nil {
		err = c.noCommand(args)
		if slices.ContainsFunc(args, isHelp) {
			_, text, _ := strings.Cut(err.Error(), "\n")
			c.out.WriteString(text + "\n")
			return nil
		}
		return err
	}
	l, err := parseLine(cmd, args[len(cmd.Words):])
	if err != nil {
		return err
	}
	if l.help {
		c.out.WriteString(helpOf(cmd))
		return nil
	}
	if l.by != "" {
		c.bot.By = l.by
	}
	return c.do(ctx, cmd, l)
}

// find is the command whose words args start with, the longest one.
func (c *client) find(args []string) *Command {
	var found *Command
	for i := range c.table.Commands {
		cmd := &c.table.Commands[i]
		n := len(cmd.Words)
		if n <= len(args) && slices.Equal(cmd.Words, args[:n]) && (found == nil || n > len(found.Words)) {
			found = cmd
		}
	}
	return found
}

// noCommand lists the commands args could have meant: as the help, or as an error.
func (c *client) noCommand(args []string) error {
	if i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") }); i >= 0 {
		args = args[:i]
	}
	var usages, all []string
	for i := range c.table.Commands {
		cmd := &c.table.Commands[i]
		if len(args) > 0 && cmd.Words[0] == args[0] {
			usages = append(usages, usageOf(cmd))
		}
		if !slices.Contains(all, cmd.Words[0]) {
			all = append(all, cmd.Words[0])
		}
	}
	text := strings.Join(usages, "\n")
	if usages == nil {
		text = "commands: " + strings.Join(append(all, c.builtin...), ", ")
	}
	name := strings.Join(args, " ")
	if len(args) > 1 {
		name = args[0] + " …" // a secret may be among the rest
	}
	return usagef("no command %q\n%s", name, text)
}

// do sends the command's request and prints its answer.
func (c *client) do(ctx context.Context, cmd *Command, l *line) error {
	if l.unconfirmed {
		who, err := c.who(ctx, cmd, l)
		if err != nil {
			return err
		}
		return usagef("%s", strings.TrimSpace(strings.Join(cmd.Words, " ")+" needs --yes\n"+who))
	}
	params, err := c.params(ctx, cmd, l.args)
	if err != nil {
		return err
	}
	target := params.Replace(cmd.Path)
	if len(l.query) > 0 {
		target += "?" + l.query.Encode()
	}
	var before []byte
	if cmd.Read != "" {
		if before, err = c.bot.Call(ctx, http.MethodGet, params.Replace(cmd.Read), nil); err != nil {
			return err
		}
	}
	body, send, err := c.request(ctx, cmd, l, before)
	if err != nil {
		return err
	}
	who, err := c.who(ctx, cmd, l) // before a kick
	if err != nil {
		return err
	}
	answer, err := c.bot.Call(ctx, cmd.Method, target, send)
	if err != nil {
		if cmd.Method != http.MethodGet && unsure(err) {
			c.note = who
			return fmt.Errorf("%w; it may have been done%s", err, again(cmd, body))
		}
		return err
	}
	if err := c.show(cmd, l, who, before, answer); err != nil {
		return err
	}
	return whole(cmd, l, body, answer)
}

// show writes the answer of a command about who; before is what an edit read.
func (c *client) show(cmd *Command, l *line, who string, before, answer []byte) error {
	switch {
	case cmd.Download:
		c.out.Write(answer)
	case l.json:
		c.note = who
		c.out.WriteString(visible(string(answer)) + "\n") // JSON still: what it writes out is in strings
	case cmd.Method == http.MethodDelete:
		c.out.WriteString(who + "deleted: " + visible(cmp.Or(strings.Join(l.args, " "), strings.Join(cmd.Words, " "))) + "\n")
	default:
		c.out.WriteString(who)
		if err := c.print(cmd, before, answer); err != nil {
			return err
		}
		if c.out.Len() == len(who) {
			c.out.WriteString("done\n")
		}
	}
	return nil
}

// who names the members a change is about, one a line, so that a wrong ID shows; "" for a read. The bot itself
// answers from its member cache.
func (c *client) who(ctx context.Context, cmd *Command, l *line) (string, error) {
	if cmd.Method == http.MethodGet {
		return "", nil
	}
	var out strings.Builder
	for _, id := range membersOf(cmd, l) {
		data, err := Bot{Client: c.bot.Client}.Call(ctx, http.MethodGet, strings.Replace(PathMember, "{user}", id, 1), nil)
		var w Who
		if err == nil {
			err = json.Unmarshal(data, &w)
		}
		if err != nil {
			return "", fmt.Errorf("member %s: %w", id, err)
		}
		name := oneLine(w.Name)
		switch {
		case w.Left && w.Loading:
			name = "unknown: the bot is still reading the members"
		case w.Left:
			name = "not in the server"
		}
		out.WriteString("member: " + id + " (" + name + ")\n")
	}
	return out.String(), nil
}

// membersOf are the IDs of members that l names.
func membersOf(cmd *Command, l *line) []string {
	var ids []string
	for i, a := range cmd.Args {
		if idKind(a.Name) == kindMember {
			ids = append(ids, l.args[i])
		}
	}
	for _, g := range l.set {
		if g.field.Kind == KindID && idKind(g.field.Name) == kindMember {
			ids = append(ids, strings.Split(g.value, ",")...)
		}
	}
	return slices.DeleteFunc(ids, func(id string) bool {
		_, err := strconv.ParseUint(id, 10, 64)
		return err != nil // refused by its own check
	})
}

// unsure reports whether the bot may have done what err is the failure of: no answer came, it failed at it, or
// it had no answer itself.
func unsure(err error) bool {
	r, refused := errors.AsType[*Refused](err)
	return !refused || slices.Contains([]string{
		"", webapi.CodeInternal, webapi.CodeTimeout, webapi.CodeDiscordUnavailable, "discord_no_answer", "github_unavailable",
	}, r.Code)
}

// again says how to send body a second time without a second action; "" for a command without a random ID.
func again(cmd *Command, body any) string {
	m, _ := body.(object)
	for i := range cmd.Fields {
		if f := &cmd.Fields[i]; f.Default == Random && m[f.Name] != nil {
			return fmt.Sprintf(": the same with --%s %v doesn't do it twice, unless the bot restarted", kebab(f.Name), m[f.Name])
		}
	}
	return ""
}

// params replaces the path's parameters by args: an ID as it is, a row's name by its ID.
func (c *client) params(ctx context.Context, cmd *Command, args []string) (*strings.Replacer, error) {
	var pairs []string
	for i, a := range cmd.Args {
		find := func(ctx context.Context, v string) (string, error) { return c.id(ctx, idKind(a.Name), v) }
		if a.List != "" {
			find = func(ctx context.Context, v string) (string, error) { return c.named(ctx, a.List, v) }
		}
		v, err := find(ctx, args[i])
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, "{"+a.Name+"}", url.PathEscape(v))
	}
	return strings.NewReplacer(pairs...), nil
}

// listed is an answer that lists things with a name.
type listed struct {
	Items    []thing `json:"items"`
	Channels []thing `json:"channels"`
	Roles    []thing `json:"roles"`
	Emoji    []thing `json:"emoji"`
	Next     string  `json:"next"`
}

// What an ID is of, as a command line names it.
const (
	kindChannel = "channel"
	kindRole    = "role"
	kindMember  = "member"
)

type thing struct {
	ID   jsontext.Value `json:"id"` // a number or a string
	Name string         `json:"name"`
}

func (t thing) id() string { return strings.Trim(string(t.ID), `"`) }

// list reads the whole list at p as bot.
func (c *client) list(ctx context.Context, bot Bot, p string) ([]thing, error) {
	if all, ok := c.lists[p]; ok {
		return all, nil
	}
	var all []thing
	target := p
	for {
		data, err := bot.Call(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		var l listed
		if err := json.Unmarshal(data, &l); err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		all = slices.Concat(all, l.Items, l.Channels, l.Roles, l.Emoji)
		if l.Next == "" {
			c.lists[p] = all
			return all, nil
		}
		target = p + "?" + url.Values{"before": {l.Next}, "limit": {strconv.Itoa(webapi.MaxLimit)}}.Encode()
	}
}

// named is the ID of the row called name in the list at p; a number is one itself, unless it is another
// row's name.
func (c *client) named(ctx context.Context, p, name string) (string, error) {
	rows, err := c.list(ctx, c.bot, p)
	if err != nil {
		return "", err
	}
	ids := idsOf(rows, name)
	switch _, notNumber := strconv.ParseUint(name, 10, 64); {
	case notNumber != nil:
		return only(ids, name)
	case len(ids) > 0 && !slices.Equal(ids, []string{name}):
		return "", usagef("%s is an ID and the name of ID %s: give an ID that is no name, or rename it", name, strings.Join(ids, ", "))
	}
	return name, nil
}

// id is v with "channel:rules" and "role:Mods" replaced by the ID, where a thing of that kind is wanted;
// anything else as it is. An ID of the other kind is refused. The bot itself is asked: the member to act as may
// lack the right to the lists, and the command checks what they may do.
func (c *client) id(ctx context.Context, want, v string) (string, error) {
	kind, name, _ := strings.Cut(v, ":")
	lists := map[string]string{kindChannel: c.table.Channels, kindRole: c.table.Roles, kindMember: ""}
	p, known := lists[want]
	if _, err := strconv.ParseUint(v, 10, 64); known && err == nil {
		return v, c.notOther(ctx, want, v, lists)
	}
	if !known || kind == v || kind != want {
		return v, nil
	}
	if p == "" {
		return "", usagef("%s: nothing lists them; give the ID", v)
	}
	rows, err := c.list(ctx, Bot{Client: c.bot.Client}, p)
	if err != nil {
		return "", err
	}
	return only(idsOf(rows, name), v)
}

// notOther refuses the ID v if it is in the list of a kind that isn't want.
func (c *client) notOther(ctx context.Context, want, v string, lists map[string]string) error {
	for kind, p := range lists {
		if kind == want || p == "" {
			continue
		}
		rows, err := c.list(ctx, Bot{Client: c.bot.Client}, p)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(rows, func(r thing) bool { return r.id() == v }) {
			return usagef("%s is a %s, not a %s", v, kind, want)
		}
	}
	return nil
}

func idsOf(rows []thing, name string) []string {
	var ids []string
	for _, r := range rows {
		if r.Name == name {
			ids = append(ids, r.id())
		}
	}
	return ids
}

// only is the one ID of ids, which what was looked up as.
func only(ids []string, what string) (string, error) {
	switch len(ids) {
	case 1:
		return ids[0], nil
	case 0:
		return "", fmt.Errorf("nothing named %q", what)
	}
	return "", fmt.Errorf("%q names several, give an ID: %s", what, strings.Join(ids, ", "))
}
