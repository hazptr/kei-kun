package main

import (
	"context"
	"errors"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/privacy"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// notPersonal are the tables without members' data, each with what it holds; a new table goes here or
// into its package's Privacy.
func notPersonal() map[string]string {
	return map[string]string{
		"goose_db_version":         "migrations",
		"binding":                  "the server",
		"binding_log":              "the server",
		"module_runs":              "each feature's last mode",
		"case_counters":            "the last case number",
		"mod_audit_cursors":        "how far Discord's audit log was read",
		"mod_channel_locks":        "what a lock changed in a channel",
		"honeypot_notice":          "the notice's message",
		"level_roles":              "roles by level",
		"level_cards":              "how the cards look",
		"levels_flush":             "whether the last write was clean",
		"levels_imports":           "imports: counts and when",
		"tag_state":                "whether tags were imported",
		"emoji_votes":              "polls: where and until when",
		"emoji_vote_images":        "emoji of the bot's application, for the polls",
		"extindex_feeds":           "extension lists",
		"extindex_packages":        "extensions",
		"extindex_changes":         "extensions",
		"extindex_state":           "extensions",
		"extannounce_posts":        "extension posts",
		"extannounce_cursor":       "extension posts",
		"github_repos":             "repositories",
		"github_hint_threads":      "threads that got a hint",
		"github_fixes":             "closed issues",
		"github_forms":             "issue forms",
		"github_filing_targets":    "repositories",
		"github_filing_revocation": "a token being revoked",
	}
}

// impersonalColumns are the columns of those tables that only look personal, each with what it holds.
func impersonalColumns() map[string]string {
	return map[string]string{
		"extindex_packages.content": "an extension's rating",
		"github_fixes.reason":       "why a notice waits, one of a few words",
		"github_forms.body":         "an issue form's file",
	}
}

// personal matches the columns that name a person or hold what one wrote.
var personal = regexp.MustCompile(
	`(^|_)(user|author|member|actor|moderator|owner|asker|pinged|target|submitter|reporter|staff)(_|$)|_by$|^(content|old_content|new_content|message_text|body|reason|display_name|username|nick|avatar)$`)

// TestPrivacyCoversSchema: every table is declared on the privacy page or in notPersonal, and none
// there has a column with a person or their words. A failure: declare the table in its package's
// Privacy (docs/development.md#the-privacy-page).
func TestPrivacyCoversSchema(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	rows, err := pool.Query(t.Context(), `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = current_schema() ORDER BY table_name, ordinal_position`)
	if err != nil {
		t.Fatal(err)
	}
	columns := map[string][]string{}
	var table, column string
	if _, err := pgx.ForEachRow(rows, []any{&table, &column}, func() error {
		columns[table] = append(columns[table], column)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, p := range privacyParts(Config{}, defaultSettings(), &featureBuild{}) {
		for _, k := range p.Declare().Keeps {
			for _, table := range k.Tables {
				declared[table] = true
				if columns[table] == nil {
					t.Errorf("%s: declared (%s), but no such table", table, k.What.English())
				}
			}
		}
	}
	exempt, fine := notPersonal(), impersonalColumns()
	for table, cols := range columns {
		_, impersonal := exempt[table]
		switch {
		case declared[table] && impersonal:
			t.Errorf("%s: both declared and in notPersonal", table)
		case declared[table]:
		case !impersonal:
			t.Errorf("%s: a new table: declare it in its package's Privacy, or list it in notPersonal", table)
		default:
			for _, col := range cols {
				if _, ok := fine[table+"."+col]; !ok && personal.MatchString(col) {
					t.Errorf("%s: in notPersonal, but its column %s names a person or holds what one wrote", table, col)
				}
			}
		}
	}
	for table := range exempt {
		if columns[table] == nil {
			t.Errorf("%s: in notPersonal, but no such table", table)
		}
	}
}

// TestPrivacyPage pins the page's text (testdata/privacy.golden, GOLDEN_UPDATE=1 writes it): with
// every feature On and every setting that keeps something, with every feature off and rows left, and
// on a new bot with nothing on. A change of the text also changes its date, textChanged in
// internal/privacy.
func TestPrivacyPage(t *testing.T) {
	t.Parallel()
	set := defaultSettings()
	logging := modlog.DefaultSettings()
	logging.AttachmentCopies = true
	spam := antispam.DefaultSettings()
	spam.HoneypotChannel = 7
	gh := github.DefaultSettings()
	gh.References, gh.Hints, gh.Fixed = true, github.HintsOn, github.FixedOn
	issues := filing.DefaultSettings()
	issues.Mode = filing.ModeOn
	set.shared.src = core.Fixed(core.Shared{Operator: "The <Example> team", Contact: "privacy@example.org"})
	set.modlog.src, set.antispam.src = core.Fixed(logging), core.Fixed(spam)
	set.github.src, set.filing.src = core.Fixed(gh), core.Fixed(issues)
	cfg := Config{OCRSocket: "/ocr.sock", GitHubToken: "x"}

	on, off := &featureBuild{built: map[string]bool{}, running: map[string]core.Mode{}}, &featureBuild{}
	shadow := &featureBuild{built: on.built, running: map[string]core.Mode{}}
	for _, f := range features() {
		on.built[f.Name], on.running[f.Name], shadow.running[f.Name] = true, core.ModeOn, core.ModeShadow
	}
	var b strings.Builder
	for _, c := range []struct {
		name string
		cfg  Config
		set  botSettings
		fb   *featureBuild
		rows allRows
	}{
		{"Every feature On, every table with rows", cfg, set, on, true},
		{"Every feature off, every table with rows", cfg, set, off, true},
		{"Every feature off, no rows", Config{}, defaultSettings(), off, false},
	} {
		page := renderPrivacy(t, c.cfg, c.set, c.fb, c.rows, i18ntest.Catalog(t).Printer())
		b.WriteString("=== " + c.name + " ===\n\n" + pageText(page) + "\n")
		if strings.Contains(page, "<script") || strings.Contains(page, "<Example>") {
			t.Errorf("%s: a script, or a name that isn't escaped", c.name)
		}
	}
	tried := renderPrivacy(t, cfg, set, shadow, true, i18ntest.Catalog(t).Printer())
	for _, text := range []string{"place on the leaderboard", "is published on GitHub"} {
		if strings.Contains(tried, text) || !strings.Contains(b.String(), text) {
			t.Errorf("%q: want it when On, and not in Shadow", text)
		}
	}
	p := filepath.Join("testdata", "privacy.golden")
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("the privacy page's text differs from %s: GOLDEN_UPDATE=1 writes it; set textChanged in internal/privacy to today; got:\n%s", p, b.String())
	}
}

// TestPrivacyPagePseudo: the page's text all comes from the catalog.
func TestPrivacyPagePseudo(t *testing.T) {
	t.Parallel()
	set := defaultSettings()
	page := renderPrivacy(t, Config{}, set, &featureBuild{}, true, i18ntest.Pseudo(t))
	_, body, _ := strings.Cut(page, "<body>")
	for _, text := range regexp.MustCompile(`<[^>]*>`).Split(body, -1) {
		i18ntest.NoEnglish(t, strings.TrimSpace(html.UnescapeString(text)))
	}
}

func renderPrivacy(t *testing.T, cfg Config, set botSettings, fb *featureBuild, rows allRows, p *i18n.Printer) string {
	t.Helper()
	s := privacy.New(privacy.Deps{Shared: orEmpty(set.shared.src), Parts: privacyParts(cfg, set, fb), DB: rows, Now: time.Now})
	page, err := s.Page(t.Context(), p, "Example")
	if err != nil {
		t.Fatal(err)
	}
	return string(page)
}

// pageText is the page as read: a line per element, a table's row on one.
func pageText(page string) string {
	_, body, _ := strings.Cut(page, "<body>")
	body = strings.NewReplacer("</td><td", " | <td", "</th><th", " | <th", "<li>", "- ", "<h2>", "\n## ", "<h3>", "\n### ", "<h1>", "# ").Replace(body)
	body = regexp.MustCompile(`<a href="([^"]*)"[^>]*>([^<]*)</a>`).ReplaceAllString(body, "[$2]($1)")
	body = regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, "")
	var out []string
	for line := range strings.SplitSeq(html.UnescapeString(body), "\n") {
		if line = strings.TrimSpace(line); line != "" || len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n")) + "\n"
}

// allRows answers the look for rows: every table has some, or none.
type allRows bool

// QueryRow is db.DBTX's.
func (a allRows) QueryRow(context.Context, string, ...any) pgx.Row { return a }

// Scan is pgx.Row's.
func (a allRows) Scan(dest ...any) error {
	for _, d := range dest {
		b, ok := d.(*bool)
		if !ok {
			return errors.New("want *bool")
		}
		*b = bool(a)
	}
	return nil
}
