// Package privacy writes the bot's public privacy page (ADR 0036) from what each part of the bot
// declares (core.Privacy) and the settings in force. The dashboard serves it. It is a shared service:
// it imports no feature; main hands it the parts.
package privacy

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
)

const (
	// textChanged is the date of the last change of the page's text, shown on it. cmd/kei-kun's
	// TestPrivacyPage fails when the text changes: change this with it.
	textChanged = "2026-12-26"
	// copiesURL documents the database's copies, which whoever runs the bot makes and keeps.
	copiesURL = "https://github.com/hazptr/kei-kun/blob/main/docs/operations.md#backups"
	// heldFor is how long the page goes by one look at which tables hold rows, heldTimeout that look's
	// time limit.
	heldFor     = 5 * time.Minute
	heldTimeout = 5 * time.Second
)

//go:embed page.html
var pageHTML string

// Part is one part of the bot that may hold members' data.
type Part struct {
	Running bool // this run: On or in Shadow and not down
	// Declare gives its declaration under its settings in force.
	Declare func() core.Privacy
}

// querier is what the look for kept rows needs of the database.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Deps are what the page is written from; all are required.
type Deps struct {
	Shared core.Source[core.Shared] // who runs the bot, and the contact
	Parts  []Part                   // in the page's order
	DB     querier                  // the pool
	Now    func() time.Time
}

// Service writes the page.
type Service struct {
	deps Deps
	page *template.Template

	mu     sync.Mutex
	held   map[string]bool // tables with rows, as of heldAt
	heldAt time.Time
}

// New returns the service.
func New(deps Deps) *Service {
	return &Service{deps: deps, page: template.Must(template.New("page").Parse(pageHTML))}
}

// Published reports whether there is a page: only with a contact, as it says that one can ask.
func (s *Service) Published() bool { return s.deps.Shared.Current().Contact != "" }

// contactURL is the link of a contact that is an email address, an https link or a Discord invite;
// "" for a line of text.
func contactURL(contact string) string {
	if strings.HasPrefix(contact, "discord.gg/") {
		contact = "https://" + contact
	}
	if strings.ContainsAny(contact, " \t") {
		return ""
	}
	if strings.HasPrefix(contact, "https://") {
		return contact
	}
	if a, err := mail.ParseAddress(contact); err == nil && a.Address == contact {
		return "mailto:" + contact
	}
	return ""
}

// row is a line of a table: its cells.
type row struct{ What, Why, Until string }

// pageData is what page.html shows. Its methods named after a message give that text.
type pageData struct {
	p *i18n.Printer

	Lang, Bot, Operator  string
	Reads, Seen          []string
	Members, Staff       []row
	Contact, ContactURL  string // ContactURL "": the contact is text
	CopiesURL, ChangedOn string
}

// Page is the page for the bot named bot ("": not known yet), in p's language.
func (s *Service) Page(ctx context.Context, p *i18n.Printer, bot string) ([]byte, error) {
	shared := s.deps.Shared.Current()
	d := pageData{
		p: p, Lang: p.Tag().String(), Bot: bot, Operator: shared.Operator,
		Contact: shared.Contact, ContactURL: contactURL(shared.Contact),
		CopiesURL: copiesURL, ChangedOn: textChanged,
	}
	if d.Bot == "" {
		d.Bot = p.Text(msgBotUnknown())
	}
	held, err := s.heldTables(ctx)
	if err != nil {
		return nil, err
	}
	for _, part := range s.deps.Parts {
		says := part.Declare()
		if part.Running {
			d.Reads = append(d.Reads, texts(p, says.Reads)...)
			d.Seen = append(d.Seen, texts(p, says.Seen)...)
		}
		for i := range says.Keeps {
			k := &says.Keeps[i]
			if (!part.Running || k.Idle) && !slices.ContainsFunc(k.Tables, func(t string) bool { return held[t] }) {
				continue
			}
			r := row{What: p.Text(k.What), Why: p.Text(k.Why), Until: p.Text(until(k, part.Running))}
			if k.Staff {
				d.Staff = append(d.Staff, r)
			} else {
				d.Members = append(d.Members, r)
			}
		}
	}
	var out bytes.Buffer
	if err := s.page.Execute(&out, d); err != nil {
		return nil, fmt.Errorf("privacy page: %w", err)
	}
	return out.Bytes(), nil
}

// until says when k is deleted while its part runs or doesn't.
func until(k *core.Kept, running bool) core.Msg {
	off := k.ByFeature && !running
	switch {
	case (off || k.Until.Pattern == "") && k.Public:
		return msgKeepsForever()
	case off:
		return msgKeepsOff()
	case k.Until.Pattern == "" && k.Staff:
		return msgKeepsForever()
	case k.Until.Pattern == "":
		return msgKeepsAsked()
	default:
		return k.Until
	}
}

func texts(p *i18n.Printer, msgs []core.Msg) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = p.Text(m)
	}
	return out
}

// heldTables are the declared tables with rows, looked up at most every heldFor. Requests wait for one look.
func (s *Service) heldTables(ctx context.Context) (map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now := s.deps.Now(); s.held == nil || now.Sub(s.heldAt) >= heldFor {
		var tables []string
		for _, part := range s.deps.Parts {
			keeps := part.Declare().Keeps
			for i := range keeps {
				tables = append(tables, keeps[i].Tables...)
			}
		}
		slices.Sort(tables)
		// The answer is every reader's, so the one who asked first can't cancel it.
		look, cancel := context.WithTimeout(context.WithoutCancel(ctx), heldTimeout)
		defer cancel()
		held, err := tablesWithRows(look, s.deps.DB, slices.Compact(tables))
		if err != nil {
			return nil, err
		}
		s.held, s.heldAt = held, now
	}
	return s.held, nil
}

// The page's own text, named in page.html.

func (d pageData) Title() string { return d.p.Text(msgTitle()) }

func (d pageData) Intro() string {
	if d.Operator == "" {
		return d.p.Text(msgIntro(d.Bot))
	}
	return d.p.Text(msgIntroOperator(d.Bot, d.Operator))
}
func (d pageData) ReadsTitle() string   { return d.p.Text(msgReadsTitle()) }
func (d pageData) ReadsDiscord() string { return d.p.Text(msgReadsDiscord()) }
func (d pageData) KeepsTitle() string   { return d.p.Text(msgKeepsTitle()) }
func (d pageData) Nothing() string      { return d.p.Text(msgKeepsNothing()) }
func (d pageData) StaffTitle() string   { return d.p.Text(msgKeepsStaff()) }
func (d pageData) Copies() string       { return d.p.Text(msgKeepsCopies()) }
func (d pageData) CopiesLink() string   { return d.p.Text(msgKeepsCopiesLink()) }
func (d pageData) SeenTitle() string    { return d.p.Text(msgSeenTitle()) }
func (d pageData) SeenStaff() string    { return d.p.Text(msgSeenStaff()) }
func (d pageData) SeenPosts() string    { return d.p.Text(msgSeenPosts()) }
func (d pageData) SeenNever() string    { return d.p.Text(msgSeenNever()) }
func (d pageData) ChoicesTitle() string { return d.p.Text(msgChoicesTitle()) }
func (d pageData) ChoicesAsk() string   { return d.p.Text(msgChoicesAsk()) }
func (d pageData) ChoicesKept() string  { return d.p.Text(msgChoicesKept()) }
func (d pageData) ChoicesAge() string   { return d.p.Text(msgChoicesAge()) }
func (d pageData) Changed() string      { return d.p.Text(msgChanged(d.ChangedOn)) }

// table is one table of what is kept, with its headings.
type table struct {
	What, Why, Until string
	Rows             []row
}

// Table is rows with the column headings.
func (d pageData) Table(rows []row) table {
	return table{What: d.p.Text(msgKeepsWhat()), Why: d.p.Text(msgKeepsWhy()), Until: d.p.Text(msgKeepsUntil()), Rows: rows}
}
