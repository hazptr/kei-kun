package levels

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestRolesAndAnnouncements: reward_roles and announce each govern their own in a module On, in all
// four combinations, and in Shadow neither happens with both on. XP counts in every one.
func TestRolesAndAnnouncements(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ roles, announce, shadow bool }{
		{}, {roles: true}, {announce: true}, {roles: true, announce: true}, {roles: true, announce: true, shadow: true},
	} {
		t.Run(fmt.Sprintf("roles %v, announce %v, shadow %v", tt.roles, tt.announce, tt.shadow), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := annSettings(AnnounceOff)
				s.RewardRoles = tt.roles
				if tt.announce {
					s.Announce = AnnounceHere
				}
				h := newRoleHarness(t, s)
				h.db.setRewards(reward{rLow, 1})
				h.cacheMember(member1)
				if tt.shadow {
					h.m.EnterShadow()
				}
				e := &annEnv{harness: h, stop: startJobs(t, h.m)}
				defer e.stop()
				synctest.Wait()
				e.say(t, member1, chanA)
				h.db.merge(member1, false, 0) // the fake's flush counts a level-up's sync without storing it
				e.flush()
				h.syncNow(t)

				if _, xp, _ := h.db.state(); xp[member1] != 100 {
					t.Errorf("stored XP = %d, want 100 (level 1)", xp[member1])
				}
				if got, want := len(roleCalls(h.rest)[member1]) == 1, tt.roles && !tt.shadow; got != want {
					t.Errorf("role given %v, want %v", got, want)
				}
				if got, want := len(e.sent()) == 1, tt.announce && !tt.shadow; got != want {
					t.Errorf("announced %v, want %v", got, want)
				}
				if _, ok := h.db.sync(member1); ok {
					t.Error("sync left for later")
				}
				for _, line := range []string{"would sync roles", "would announce"} {
					if got := h.logs.count(slog.LevelInfo, line) == 1; got != tt.shadow {
						t.Errorf("%q logged %v, want %v", line, got, tt.shadow)
					}
				}
			})
		})
	}
}

// TestResyncRolesOff: a resync asked for while reward_roles is off is answered as ever, changes no
// role and leaves nothing that turning it on would run.
func TestResyncRolesOff(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	addReward(t, pool, g, rLow, 5)
	putXP(t, pool, g, member1, Cum(6), false)
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, next_at, attempts) VALUES ($1, $2, now() + interval '1 hour', 3), ($3, $2, now(), 0)`,
		db.ID64(g), db.ID64(member2), db.ID64(otherGuild))
	h := pgModule(t, pool, g, newClock())
	cacheRoles(h)
	h.cacheMember(member1)
	rec, _ := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{}, viewer: staffViewer()})
	if got := decodeAs[Resynced](t, rec, http.StatusOK); got.Queued != 1 || got.Outbox != (Outbox{Due: 1, Retrying: 1}) {
		t.Errorf("resynced %+v", got)
	}
	h.m.rolesync(t.Context())
	if n := syncCount(t, pool, g); n != 0 || len(h.m.queuedSyncs()) != 0 {
		t.Errorf("%d syncs stored, %v queued; want none", n, h.m.queuedSyncs())
	}
	if n := syncCount(t, pool, otherGuild); n != 1 {
		t.Errorf("%d syncs in the other guild, want 1", n)
	}
	h.set.update(func(s *Settings) { s.RewardRoles = true })
	h.m.rolesync(t.Context())
	if got := h.m.queuedSyncs(); len(got) != 0 || len(h.rest.Calls()) != 0 {
		t.Errorf("after turning it on: queued %v, calls %v; want none", got, h.rest.Calls())
	}
}

// migrationHalves are the Up and the Down of the migration that split levels.shadow.
func migrationHalves(t *testing.T) (up, down string) {
	t.Helper()
	src, err := os.ReadFile("../db/migrations/00060_levels_reward_roles.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(src), "-- +goose Down")
	if !ok {
		t.Fatal("no Down section")
	}
	return up, down
}

// levelsDocs are the stored levels document and its audit rows', by version.
func levelsDocs(t *testing.T, pool *pgxpool.Pool) (current string, audit []string) {
	t.Helper()
	err := pool.QueryRow(t.Context(), `SELECT value::text,
		(SELECT array_agg(a.value::text ORDER BY a.version) FROM guild_settings_audit a WHERE a.guild_id = s.guild_id AND a.grp = s.grp)
		FROM guild_settings s WHERE s.guild_id = $1 AND s.grp = 'levels'`, db.ID64(discordtest.GuildID)).Scan(&current, &audit)
	if err != nil {
		t.Fatal(err)
	}
	return current, audit
}

func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if err := errors.Join(json.Unmarshal([]byte(a), &x), json.Unmarshal([]byte(b), &y)); err != nil {
		t.Fatalf("%s, %s: %v", a, b, err)
	}
	return reflect.DeepEqual(x, y)
}

// TestSplitMigration: levels.shadow becomes reward_roles and announce from every state it was
// stored in, nothing that was silent starting; the document loads, the latest audit row follows, the
// older ones and other groups stay, and Down reads back as silent wherever the old shape can't say it.
func TestSplitMigration(t *testing.T) {
	t.Parallel()
	const silent = `{"reward_roles": false, "announce": "off", "announce_channel": "5"}`
	for _, tt := range []struct {
		name, old, want, down string
		roles                 bool
		announce              AnnounceMode
	}{
		{
			"stored true", `{"shadow": true, "announce": "channel", "announce_channel": "5"}`, silent,
			`{"shadow": true, "announce": "off", "announce_channel": "5"}`, false, AnnounceOff,
		},
		{
			"stored false", `{"shadow": false, "announce": "channel", "announce_channel": "5"}`,
			`{"reward_roles": true, "announce": "channel", "announce_channel": "5"}`,
			`{"shadow": false, "announce": "channel", "announce_channel": "5"}`, true, AnnounceChannel,
		},
		{"stored false, announcements by default", `{"shadow": false}`, `{"reward_roles": true}`, `{"shadow": false}`, true, AnnounceOff},
		{
			"nothing stored", `{"announce": "channel", "announce_channel": "5"}`, silent,
			`{"shadow": true, "announce": "off", "announce_channel": "5"}`, false, AnnounceOff,
		},
		{"empty", `{}`, `{"reward_roles": false, "announce": "off"}`, `{"shadow": true, "announce": "off"}`, false, AnnounceOff},
		{
			"unreadable", `{"shadow": "no", "announce": "here"}`, `{"reward_roles": false, "announce": "off"}`,
			`{"shadow": true, "announce": "off"}`, false, AnnounceOff,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			g := db.ID64(discordtest.GuildID)
			up, down := migrationHalves(t)
			const first = `{"shadow": true, "announce": "here"}`
			exec(t, pool, `INSERT INTO guild_settings (guild_id, grp, value, version) VALUES ($1, 'levels', $2, 2), ($1, 'tags', '{"shadow": true}', 1)`, g, tt.old)
			exec(t, pool, `INSERT INTO guild_settings_audit (guild_id, grp, version, value, via)
				VALUES ($1, 'levels', 1, $2, 'seed'), ($1, 'levels', 2, $3, 'cli'), ($1, 'tags', 1, '{"shadow": true}', 'seed')`, g, first, tt.old)
			check := func(step, want string) {
				t.Helper()
				if cur, audit := levelsDocs(t, pool); !sameJSON(t, cur, want) || len(audit) != 2 || !sameJSON(t, audit[0], first) || !sameJSON(t, audit[1], want) {
					t.Errorf("%s: %s, audit %q; want %s, its latest audit row alike and the first untouched", step, cur, audit, want)
				}
				var tags int
				if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM guild_settings s JOIN guild_settings_audit a USING (guild_id, grp, version)
					WHERE grp = 'tags' AND s.value = '{"shadow": true}' AND a.value = s.value`).Scan(&tags); err != nil || tags != 1 {
					t.Errorf("%s: tags changed (%d, %v)", step, tags, err)
				}
			}
			exec(t, pool, up)
			check("up", tt.want)

			reg := settings.NewRegistry(pool, discordtest.GuildID, i18ntest.English(t), slog.New(slog.DiscardHandler))
			live, rep, err := settings.Register(t.Context(), reg, SettingsSpec(), nil)
			if err != nil || live == nil {
				t.Fatalf("register: %v, problems %v", err, rep.Problems)
			}
			if s := live.Current(); s.RewardRoles != tt.roles || s.Announce != tt.announce {
				t.Errorf("reads as roles %v, announce %q; want %v, %q", s.RewardRoles, s.Announce, tt.roles, tt.announce)
			}
			grp, ok := reg.Group("levels")
			if !ok {
				t.Fatal("no levels group")
			}
			if hist, err := grp.History(t.Context(), 0, 10); err != nil || len(hist) != 2 || hist[0].After["reward_roles"] == nil || hist[0].Before["shadow"] == nil {
				t.Errorf("history %+v, %v; want the first version as written, the latest in the new shape", hist, err)
			}

			exec(t, pool, down)
			check("down", tt.down)
			exec(t, pool, up)
			if cur, _ := levelsDocs(t, pool); !sameJSON(t, cur, tt.want) {
				t.Errorf("up again: %s, want %s", cur, tt.want)
			}
		})
	}
}

// TestSplitDownRolesOff: announcements without reward roles, which the old shape can't hold, go
// silent on the way down.
func TestSplitDownRolesOff(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	_, down := migrationHalves(t)
	exec(t, pool, `INSERT INTO guild_settings (guild_id, grp, value, version) VALUES ($1, 'levels', '{"announce": "here"}', 1)`, db.ID64(discordtest.GuildID))
	exec(t, pool, down)
	if cur, _ := levelsDocs(t, pool); !sameJSON(t, cur, `{"shadow": true, "announce": "here"}`) {
		t.Errorf("down: %s", cur)
	}
}

// TestRewardRolesBeforeMode: the switch leads the role rewards section, the mode it leaves unused after it.
func TestRewardRolesBeforeMode(t *testing.T) {
	t.Parallel()
	fields := SettingsSpec().Fields
	got := make([]string, 0, len(fields))
	for _, f := range fields {
		got = append(got, f.Info().Key)
	}
	if i := slices.Index(got, keyRewardRoles); i < 0 || got[i+1] != keyRewardMode || slices.Contains(got, "shadow") {
		t.Errorf("fields %q", got)
	}
}
