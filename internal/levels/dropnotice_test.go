package levels

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// parts are a not-recorded period with more members than listed and a capped shutdown period.
func noticeParts() []dropPart {
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	subjects := []snowflake.ID{member1, member2}
	return []dropPart{
		{r: dropnote.Report{Since: at, Last: at.Add(time.Minute), Subjects: subjects, Distinct: 5, Units: map[string]int64{kindNotRecorded: 9}}},
		{lost: true, r: dropnote.Report{Since: at, Last: at, Subjects: subjects, Distinct: 3, Capped: true, Units: map[string]int64{kindLost: 3}}},
	}
}

// TestDropNotice: the notice in English, an embed per period, the members as IDs in a code
// block, pinging nobody, not in the First lane.
func TestDropNotice(t *testing.T) {
	t.Parallel()
	p := dropNotice(i18ntest.Catalog(t).Printer().Text, noticeParts(), time.Unix(0, 0))
	if len(p.Embeds) != 2 || p.First || p.AllowedMentions == nil || len(p.AllowedMentions.Parse) != 0 {
		t.Fatalf("post = %+v, want two embeds, pinging nobody, not First", p)
	}
	at := noticeParts()[0].r.Since
	want := []struct{ title, first, more string }{
		{"XP not recorded for 5 members", "The XP buffer was full from " + discordfmt.Full(at) + " to " +
			discordfmt.Full(at.Add(time.Minute)) + ".", "…and 3 more"},
		{"XP lost for 3 members", "The bot shut down without saving XP.", "…and more than 1 more"},
	}
	for i, e := range p.Embeds {
		if e.Title != want[i].title || !strings.HasPrefix(e.Description, want[i].first) ||
			!strings.Contains(e.Description, "```\n"+member1.String()+"\n"+member2.String()+"\n```") ||
			!strings.HasSuffix(e.Description, want[i].more) {
			t.Errorf("embed %d = %q / %q", i, e.Title, e.Description)
		}
	}
}

// TestDropNoticePseudo: every word of the notice comes from the catalog (en-XA).
func TestDropNoticePseudo(t *testing.T) {
	t.Parallel()
	p := dropNotice(i18ntest.Pseudo(t).Text, noticeParts(), time.Unix(0, 0))
	for _, e := range p.Embeds {
		head, _, _ := strings.Cut(e.Description, "\n```")
		_, more, _ := strings.Cut(e.Description, "```\n")
		_, more, _ = strings.Cut(more, "```")
		i18ntest.NoEnglish(t, e.Title, head, strings.TrimPrefix(more, "\n"))
	}
}

// TestDropNoticeFits: a notice listing dropnote.Listed members of the largest IDs fits an embed.
func TestDropNoticeFits(t *testing.T) {
	t.Parallel()
	ids := make([]snowflake.ID, dropnote.Listed)
	for i := range ids {
		ids[i] = snowflake.ID(1<<62 + i)
	}
	parts := noticeParts()
	for i := range parts {
		parts[i].r.Subjects, parts[i].r.Distinct = ids, dropnote.MaxSubjects
	}
	for _, e := range dropNotice(i18ntest.Pseudo(t).Text, parts, time.Unix(0, 0)).Embeds {
		if n := utf8.RuneCountInString(e.Description); n >= 4096 || utf8.RuneCountInString(e.Title) > 256 {
			t.Errorf("embed of %d characters, title %q; want under 4096 and 256", n, e.Title)
		}
	}
}
