package dashboard_test

import (
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const botRole snowflake.ID = 31

// emojiDashboard is a dashboard listing the server's emoji through r at k's time, the bot a member
// holding botRole, with a staff viewer.
func emojiDashboard(t *testing.T, r *discordtest.Rest, k *clocktest.Clock) *dashboard.Dashboard {
	t.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	deps := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	caches := discordtest.Caches()
	caches.AddMember(discord.Member{GuildID: testGuild, User: discord.User{ID: discordtest.SelfID}, RoleIDs: []snowflake.ID{botRole}})
	deps.Emoji, deps.Names, deps.SelfCache, deps.Now = r, caches, caches, k.Now
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 9, Name: "mod"}))
	return d
}

func wantEmoji(t *testing.T, d *dashboard.Dashboard, code int, body string) {
	t.Helper()
	rec := do(t, d, http.MethodGet, dashboard.PathEmoji, nil)
	if rec.Code != code || body != "" && rec.Body.String() != body {
		t.Errorf("%d %s\nwant %d %s", rec.Code, rec.Body, code, body)
	}
}

// TestEmojiUsable: by name, without those the server lost or that need a role the bot lacks.
func TestEmojiUsable(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	d := emojiDashboard(t, r, newClock())
	r.SetEmojis(testGuild, []discord.Emoji{
		{ID: 1, Name: "wave", Available: true, Animated: true},
		{ID: 2, Name: "Blob", Available: true},
		{ID: 3, Name: "lost"},
		{ID: 4, Name: "others", Available: true, Roles: []snowflake.ID{77}},
		{ID: 5, Name: "ours", Available: true, Roles: []snowflake.ID{77, botRole}},
	})
	wantEmoji(t, d, http.StatusOK, `{"emoji":[{"id":"2","name":"Blob","animated":false},`+
		`{"id":"5","name":"ours","animated":false},{"id":"1","name":"wave","animated":true}]}`)
}

// TestEmojiKept: Discord is asked at most once a minute, a failure keeps the last list and isn't
// repeated at once, and without a list the answer is discord_unavailable.
func TestEmojiKept(t *testing.T) {
	t.Parallel()
	r, k := &discordtest.Rest{}, newClock()
	d := emojiDashboard(t, r, k)
	r.SetEmojis(testGuild, []discord.Emoji{{ID: 1, Name: "one", Available: true}})
	one := `{"emoji":[{"id":"1","name":"one","animated":false}]}`
	asked := func(want int) {
		t.Helper()
		if n := len(r.Calls()); n != want {
			t.Errorf("asked %d times, want %d", n, want)
		}
	}
	wantEmoji(t, d, http.StatusOK, one)
	r.SetEmojis(testGuild, []discord.Emoji{{ID: 2, Name: "two", Available: true}})
	k.Advance(59 * time.Second)
	wantEmoji(t, d, http.StatusOK, one)
	asked(1)
	k.Advance(time.Second)
	wantEmoji(t, d, http.StatusOK, `{"emoji":[{"id":"2","name":"two","animated":false}]}`)
	asked(2)

	r.Fail(discordtest.MethodGetEmojis, errors.New("down"))
	k.Advance(time.Minute)
	for range 3 {
		wantEmoji(t, d, http.StatusOK, `{"emoji":[{"id":"2","name":"two","animated":false}]}`)
	}
	asked(3)
	k.Advance(30 * time.Second)
	wantEmoji(t, d, http.StatusOK, "")
	asked(4)

	failing := &discordtest.Rest{}
	failing.Fail(discordtest.MethodGetEmojis, errors.New("down"))
	d = emojiDashboard(t, failing, k)
	wantEmoji(t, d, http.StatusServiceUnavailable, "")
	wantEmoji(t, d, http.StatusServiceUnavailable, "")
	if n := len(failing.Calls()); n != 1 {
		t.Errorf("asked %d times after a failure, want 1", n)
	}
}
