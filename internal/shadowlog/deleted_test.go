package shadowlog

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/testdb"
)

func deleteOne(t *testing.T, s *Service, id snowflake.ID) {
	t.Helper()
	if err := s.onDelete(t.Context(), &events.GuildMessageDelete{GenericGuildMessage: &events.GenericGuildMessage{MessageID: id, ChannelID: openCh}}); err != nil {
		t.Fatal(err)
	}
}

func deleteBulk(t *testing.T, s *Service, ids ...snowflake.ID) {
	t.Helper()
	if err := s.onBulkDelete(t.Context(), &gwext.GuildMessageDeleteBulk{ChannelID: openCh, MessageIDs: ids}); err != nil {
		t.Fatal(err)
	}
}

// TestDeleted: a deleted message's text and the answer to it go from its entries, stored, waiting or
// recorded after the delete; the entries stay, say so and lead to the channel. Others keep theirs.
func TestDeleted(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := newService(t, pool, at(t0))
	add := func(id snowflake.ID) {
		s.For("tags").Record(t.Context(), Entry{Kind: KindTag, Channel: openCh, Message: id, Content: "said", Detail: Detail{Name: "n", Text: "answer"}})
	}
	for id := snowflake.ID(1); id <= 4; id++ {
		add(id)
	}
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	add(5)
	add(6)
	deleteOne(t, s, 1)
	deleteBulk(t, s, 2, 3, 5, 99)
	deleteOne(t, s, 7)
	add(7)
	for _, w := range s.waiting {
		if gone := *w.Message != 6; w.Detail.Deleted != gone || (w.Content == "") != gone || (w.Detail.Text == "") != gone {
			t.Errorf("waiting entry of %d: %+v", *w.Message, w)
		}
	}
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := getEntries(t, s, admin(), "")
	if err != nil || len(got.Items) != 7 {
		t.Fatalf("%d entries, %v", len(got.Items), err)
	}
	base := "https://discord.com/channels/" + guildID.String() + "/1"
	for i := range got.Items {
		id := snowflake.ID(7 - i) // newest first
		content, url, detail := "", base, Detail{Name: "n", Deleted: true}
		if id == 4 || id == 6 {
			content, url, detail = "said", base+"/"+id.String(), Detail{Name: "n", Text: "answer"}
		}
		if e := got.Items[i]; e.Content != content || e.URL != url || !reflect.DeepEqual(e.Detail, detail) {
			t.Errorf("entry of %d: %+v", id, e)
		}
	}
	if len(s.del.blank) != 0 {
		t.Errorf("%d messages still to blank", len(s.del.blank))
	}
}

// TestDeletedThread: a deleted thread or channel takes the texts of its entries along, stored, waiting or
// recorded after the delete; what the bot itself would have posted there stays, and so do another
// thread's entries and that of a message with the thread's ID, which it was started from.
func TestDeletedThread(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := newService(t, pool, at(t0))
	add := func(ch, message snowflake.ID, content string) {
		s.For("tags").Record(t.Context(), Entry{Kind: KindTag, Channel: ch, Message: message, Content: content, Detail: Detail{Text: content}})
	}
	add(thread, 100, "stored")
	add(thread, 0, "bot")
	add(noHistory, 101, "kept out")
	add(openCh, thread, "starter")
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	add(thread, 102, "waiting")
	if err := s.onThreadDelete(t.Context(), discordtest.ThreadDelete(nil, guildID, openCh, thread, discord.GuildThread{})); err != nil {
		t.Fatal(err)
	}
	add(thread, 103, "late")
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func(when string, want ...string) {
		t.Helper()
		got, err := getEntries(t, s, admin(), "")
		if err != nil {
			t.Fatal(err)
		}
		texts := make([]string, len(got.Items))
		for i := range got.Items {
			e := got.Items[i]
			texts[i] = e.Content + e.Detail.Text
			if e.Detail.Deleted {
				texts[i] += "deleted"
			}
		}
		if !slices.Equal(texts, want) {
			t.Errorf("%s: %q, want %q", when, texts, want)
		}
	}
	check("the thread", "deleted", "deleted", "starterstarter", "", "botbot", "deleted")
	if err := s.onChannelDelete(t.Context(), discordtest.ChannelDelete(nil, guildID, openCh, nil)); err != nil {
		t.Fatal(err)
	}
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("the channel", "deleted", "deleted", "deleted", "", "botbot", "deleted")
	if len(s.delChannels.blank) != 0 {
		t.Errorf("%d channels still to blank", len(s.delChannels.blank))
	}
}

// TestDeletedWhileStoring: a message deleted while its entry is on its way to the table is blanked by
// the same write.
func TestDeletedWhileStoring(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "LOCK TABLE shadow_log"); err != nil { // holds the insert
		t.Fatal(err)
	}
	s := newService(t, pool, at(t0))
	s.For("tags").Record(t.Context(), Entry{Kind: KindTag, Channel: openCh, Message: 8, Content: "said"})
	done := make(chan error, 1)
	go func() { done <- s.write(t.Context()) }()
	for held := false; !held; {
		if err := pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND relation = 'shadow_log'::regclass)").Scan(&held); err != nil {
			t.Fatal(err)
		}
	}
	deleteOne(t, s, 8)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := stored(t, pool); !reflect.DeepEqual(got, []string{"tags tag "}) {
		t.Errorf("stored %q", got)
	}
}

// TestDeletedBounds: deleted messages are remembered for a while and up to a bound; those past it whose
// stored entries can't be blanked are counted and shown.
func TestDeletedBounds(t *testing.T) {
	t.Parallel()
	now := t0
	s := newService(t, nil, func() time.Time { return now })
	ids := make([]snowflake.ID, maxDeleted+2)
	for i := range ids {
		ids[i] = snowflake.ID(i + 1)
	}
	deleteBulk(t, s, ids...)
	first, last := int64(1), int64(len(ids))
	if len(s.del.gone) != maxDeleted || len(s.del.order) != maxDeleted || s.del.has(&first) || !s.del.has(&last) {
		t.Errorf("%d remembered, %d in order", len(s.del.gone), len(s.del.order))
	}
	h := s.Health(t.Context())
	if q := h.Queues[1]; q.Waiting != maxDeleted || q.Dropped != 2 || h.Worst() != core.StateDegraded {
		t.Errorf("health %+v", h)
	}
	now = now.Add(rememberFor)
	deleteOne(t, s, 5)
	deleteOne(t, s, snowflake.ID(last)+1)
	if len(s.del.gone) != 1 && len(s.del.gone) != 2 || s.del.has(&last) {
		t.Errorf("%d remembered after %s", len(s.del.gone), rememberFor)
	}
}

// TestDeletedRetried: a failed write keeps the messages to blank.
func TestDeletedRetried(t *testing.T) {
	t.Parallel()
	s := newService(t, downPool(t), at(t0))
	deleteOne(t, s, 8)
	if err := s.write(t.Context()); err == nil || len(s.del.blank) != 1 {
		t.Errorf("write %v, %d to blank", err, len(s.del.blank))
	}
}

// runJobs runs the service's jobs until the test ends; one it cuts short may say so.
func runJobs(t *testing.T, s *Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	jobs := s.Jobs()
	done := make(chan error, len(jobs))
	for _, j := range jobs {
		go func() { done <- j.Run(ctx) }()
	}
	t.Cleanup(func() {
		cancel()
		for range jobs {
			if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}
	})
}
