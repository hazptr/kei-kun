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
	cmd     *Command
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
	c.cmd = cmd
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
	if len(args) > 0 && slices.Contains(c.table.Open, args[0]) {
		return usagef("%s: no commands yet, dashboard only\n%s", args[0], text)
	}
	return usagef("no command %q\n%s", strings.Join(args, " "), text)
}

// do sends the command's request and prints its answer.
func (c *client) do(ctx context.Context, cmd *Command, l *line) error {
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
	answer, err := c.bot.Call(ctx, cmd.Method, target, send)
	if err != nil {
		if cmd.Method != http.MethodGet && unsure(err) {
			return fmt.Errorf("%w; it may have been done", err)
		}
		return err
	}
	switch {
	case cmd.Download:
		c.out.Write(answer)
	case l.json:
		c.out.WriteString(visible(string(answer)) + "\n") // JSON still: what it writes out is in strings
	case cmd.Method == http.MethodDelete:
		c.out.WriteString("deleted: " + visible(cmp.Or(strings.Join(l.args, " "), strings.Join(cmd.Words, " "))) + "\n")
	default:
		if err := c.print(cmd, before, answer); err != nil {
			return err
		}
	}
	return whole(cmd, l, body, answer)
}

// unsure reports whether the bot may have done what err is the failure of: no answer came, or it failed at it.
func unsure(err error) bool {
	r, refused := errors.AsType[*Refused](err)
	return !refused || slices.Contains([]string{"", webapi.CodeInternal, webapi.CodeTimeout}, r.Code)
}

// params replaces the path's parameters by args: an ID as it is, a row's name by its ID.
func (c *client) params(ctx context.Context, cmd *Command, args []string) (*strings.Replacer, error) {
	var pairs []string
	for i, a := range cmd.Args {
		find := func(ctx context.Context, v string) (string, error) { return c.id(ctx, a.Name, v) }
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
	Next     string  `json:"next"`
}

type thing struct {
	ID   jsontext.Value `json:"id"` // a number or a string
	Name string         `json:"name"`
}

func (t thing) id() string { return strings.Trim(string(t.ID), `"`) }

// list reads the whole list at p.
func (c *client) list(ctx context.Context, p string) ([]thing, error) {
	if all, ok := c.lists[p]; ok {
		return all, nil
	}
	var all []thing
	target := p
	for {
		data, err := c.bot.Call(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		var l listed
		if err := json.Unmarshal(data, &l); err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		all = slices.Concat(all, l.Items, l.Channels, l.Roles)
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
	rows, err := c.list(ctx, p)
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
// anything else as it is. An ID of the other kind is refused.
func (c *client) id(ctx context.Context, want, v string) (string, error) {
	kind, name, _ := strings.Cut(v, ":")
	lists := map[string]string{"channel": c.cmd.Channels, "role": c.cmd.Roles, "member": ""}
	p, known := lists[want]
	if _, err := strconv.ParseUint(v, 10, 64); known && err == nil {
		return v, c.notOther(ctx, want, v, lists)
	}
	if !known || kind == v || kind != want {
		return v, nil
	}
	if p == "" {
		return "", usagef("%s: no feature lists them; give the ID", v)
	}
	rows, err := c.list(ctx, p)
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
		rows, err := c.list(ctx, p)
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
