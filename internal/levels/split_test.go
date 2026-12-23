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
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/disgoorg/snowflake/v2"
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

// TestResyncRolesOff: a resync asked for while reward_roles is off, for all or for one member, is
// refused, queues nothing and isn't audited; rolesync deletes the rows stored before, and turning it
// on runs none of them.
func TestResyncRolesOff(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	addReward(t, pool, g, rLow, 5)
	putXP(t, pool, g, member1, Cum(6), false)
	h := pgModule(t, pool, g, newClock())
	cacheRoles(h)
	h.cacheMember(member1)
	h.cacheMember(member2)
	for _, req := range []ResyncRequest{{}, {Member: member1}} {
		rec, summary := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: req, viewer: staffViewer()})
		if f := refusedField(t, rec); f.Field != "" || f.Message != "Give reward roles: off." || summary != "" {
			t.Errorf("resync of %d: refused %+v, audited %q", req.Member, f, summary)
		}
	}
	if n := syncCount(t, pool, g); n != 0 {
		t.Errorf("%d syncs queued, want none", n)
	}
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, next_at, attempts)
		VALUES ($1, $3, now(), 0), ($1, $4, now() + interval '1 hour', 3), ($2, $4, now(), 0)`,
		db.ID64(g), db.ID64(otherGuild), db.ID64(member1), db.ID64(member2))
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

// levelsDocs are guild's stored levels document and its audit rows', by version.
func levelsDocs(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) (current string, audit []string) {
	t.Helper()
	err := pool.QueryRow(t.Context(), `SELECT value::text,
		(SELECT array_agg(a.value::text ORDER BY a.version) FROM guild_settings_audit a WHERE a.guild_id = s.guild_id AND a.grp = s.grp)
		FROM guild_settings s WHERE s.guild_id = $1 AND s.grp = 'levels'`, db.ID64(guild)).Scan(&current, &audit)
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

// splitState is a state levels.shadow was stored in: the old document, what the migration makes of
// it, what Down makes of that, and whether it gave roles and announced.
type splitState struct {
	name, old, up, down string
	roles               bool
	announce            AnnounceMode
}

// splitStates are the states to migrate from.
func splitStates() []splitState {
	return []splitState{
		{
			"stored true", `{"shadow": true, "announce": "channel", "announce_channel": "5"}`,
			`{"reward_roles": false, "announce": "off", "announce_channel": "5"}`,
			`{"shadow": true, "announce": "off", "announce_channel": "5"}`, false, AnnounceOff,
		},
		{
			"stored false", `{"shadow": false, "announce": "channel", "announce_channel": "5"}`,
			`{"reward_roles": true, "announce": "channel", "announce_channel": "5"}`,
			`{"shadow": false, "announce": "channel", "announce_channel": "5"}`, true, AnnounceChannel,
		},
		{"stored false, announcements by default", `{"shadow": false}`, `{"reward_roles": true}`, `{"shadow": false}`, true, AnnounceOff},
		{
			"nothing stored", `{"announce": "channel", "announce_channel": "5"}`,
			`{"reward_roles": false, "announce": "off", "announce_channel": "5"}`,
			`{"shadow": true, "announce": "off", "announce_channel": "5"}`, false, AnnounceOff,
		},
		{"empty", `{}`, `{"reward_roles": false, "announce": "off"}`, `{"shadow": true, "announce": "off"}`, false, AnnounceOff},
		{
			"unreadable", `{"shadow": "no", "announce": "here"}`, `{"reward_roles": false, "announce": "off"}`,
			`{"shadow": true, "announce": "off"}`, false, AnnounceOff,
		},
	}
}

// putSplitStates stores guild's levels group with one version per splitStates entry, starting at
// its index first, so the last of them is current; the entries' indexes by version are returned.
func putSplitStates(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID, first int) []int {
	t.Helper()
	states := splitStates()
	order := make([]int, len(states))
	for i := range order {
		order[i] = (first + i) % len(states)
	}
	exec(t, pool, `INSERT INTO guild_settings (guild_id, grp, value, version) VALUES ($1, 'levels', $2, $3)`,
		db.ID64(guild), states[order[len(order)-1]].old, len(order))
	for i, n := range order {
		exec(t, pool, `INSERT INTO guild_settings_audit (guild_id, grp, version, value, via) VALUES ($1, 'levels', $2, $3, 'cli')`,
			db.ID64(guild), i+1, states[n].old)
	}
	return order
}

// TestSplitMigration: levels.shadow becomes reward_roles and announce from every state it was
// stored in, nothing that was silent starting, in the current document and every audit row of each
// server; another group stays; and Down reads back as silent wherever the old shape can't say it.
func TestSplitMigration(t *testing.T) {
	t.Parallel()
	states := splitStates()
	up, down := migrationHalves(t)
	for first := range states { // each state current once, beside another in a second server
		t.Run(states[(first+len(states)-1)%len(states)].name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			orders := map[snowflake.ID][]int{
				discordtest.GuildID: putSplitStates(t, pool, discordtest.GuildID, first),
				otherGuild:          putSplitStates(t, pool, otherGuild, first+1),
			}
			exec(t, pool, `INSERT INTO guild_settings (guild_id, grp, value, version) VALUES ($1, 'tags', '{"shadow": true}', 1)`, db.ID64(discordtest.GuildID))
			exec(t, pool, `INSERT INTO guild_settings_audit (guild_id, grp, version, value, via) VALUES ($1, 'tags', 1, '{"shadow": true}', 'seed')`,
				db.ID64(discordtest.GuildID))
			check := func(step string, want func(n int) string) {
				t.Helper()
				for guild, order := range orders {
					cur, audit := levelsDocs(t, pool, guild)
					if w := want(order[len(order)-1]); !sameJSON(t, cur, w) {
						t.Errorf("%s, server %d: %s, want %s", step, guild, cur, w)
					}
					for i, n := range order {
						if w := want(n); !sameJSON(t, audit[i], w) {
							t.Errorf("%s, server %d, version %d (%s): %s, want %s", step, guild, i+1, states[n].name, audit[i], w)
						}
					}
				}
				var tags int
				if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM guild_settings s JOIN guild_settings_audit a USING (guild_id, grp, version)
					WHERE grp = 'tags' AND s.value = '{"shadow": true}' AND a.value = s.value`).Scan(&tags); err != nil || tags != 1 {
					t.Errorf("%s: tags changed (%d, %v)", step, tags, err)
				}
			}
			exec(t, pool, up)
			check("up", func(n int) string { return states[n].up })
			exec(t, pool, down)
			check("down", func(n int) string { return states[n].down })
			exec(t, pool, up)
			check("up again", func(n int) string { return states[n].up })
		})
	}
}

// TestSplitRestore: after the migration, restoring a revision written before it, as the dashboard
// does (its values, and a reset of every setting it lacks), gives roles and announces as that
// revision did, whatever its state, in each of two servers.
func TestSplitRestore(t *testing.T) {
	t.Parallel()
	pool, states := testdb.Pool(t), splitStates()
	up, _ := migrationHalves(t)
	orders := map[snowflake.ID][]int{
		discordtest.GuildID: putSplitStates(t, pool, discordtest.GuildID, 0),
		otherGuild:          putSplitStates(t, pool, otherGuild, 2),
	}
	exec(t, pool, up)
	for guild, order := range orders {
		reg := settings.NewRegistry(pool, guild, i18ntest.English(t), slog.New(slog.DiscardHandler))
		live, rep, err := settings.Register(t.Context(), reg, SettingsSpec(), nil)
		if err != nil || live == nil {
			t.Fatalf("register: %v, problems %v", err, rep.Problems)
		}
		grp, ok := reg.Group("levels")
		if !ok {
			t.Fatal("no levels group")
		}
		check := func(when string, n int) {
			t.Helper()
			if s, st := live.Current(), states[n]; s.RewardRoles != st.roles || s.Announce != st.announce {
				t.Errorf("server %d, %s, %s: roles %v, announce %q; want %v, %q", guild, when, st.name, s.RewardRoles, s.Announce, st.roles, st.announce)
			}
		}
		check("loaded", order[len(order)-1])
		for i, n := range order {
			// The other way round first, so the restore has both to change back.
			doc, err := grp.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			doc, err = grp.Set(t.Context(), settings.Actor{Via: settings.ViaDashboard}, settings.Patch{
				BaseVersion: doc.Version,
				Values: map[string]json.RawMessage{
					keyRewardRoles: json.RawMessage(strconv.FormatBool(!states[n].roles)), keyAnnounce: json.RawMessage(`"here"`),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			found, err := grp.History(t.Context(), int64(i+2), 1)
			if err != nil || len(found) != 1 || found[0].Version != int64(i+1) {
				t.Fatalf("revision %d: %+v, %v", i+1, found, err)
			}
			p := settings.Patch{BaseVersion: doc.Version, Values: found[0].After}
			for key := range doc.Values {
				if _, held := found[0].After[key]; !held {
					p.Reset = append(p.Reset, key)
				}
			}
			if _, err := grp.Set(t.Context(), settings.Actor{Via: settings.ViaDashboard}, p); err != nil {
				t.Fatalf("restore %s: %v", states[n].name, err)
			}
			check("restored", n)
		}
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
	if cur, _ := levelsDocs(t, pool, discordtest.GuildID); !sameJSON(t, cur, `{"shadow": true, "announce": "here"}`) {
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
