package levels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The roles of the section tests, besides cacheRoles': a free role, the viewer's, and one between
// the viewer's and the bot's.
const (
	rFree      = snowflake.ID(1215000000000000310) // position 6
	rViewer    = snowflake.ID(1215000000000000311) // position 7, the staff viewer's
	rAboveYou  = snowflake.ID(1215000000000000312) // position 8: below the bot, above the viewer
	rStaff     = snowflake.ID(1215000000000000313) // the access document's Staff role, position 0
	staffUser  = snowflake.ID(1215000000000000500)
	memberUser = snowflake.ID(1215000000000000501)
)

// newSectionHarness is a harness with cacheRoles, the section's roles, and the rewards rGone (a
// deleted role) at 15, rHigh at 30 and rManaged at 40 besides cacheRoles'.
func newSectionHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, enabled(), time.Now, maxHeld)
	cacheRoles(h)
	roles := []discord.Role{
		{ID: rFree, Position: 6, Name: "Free", Color: 0xabcdef},
		{ID: rViewer, Position: 7, Name: "Mods"},
		{ID: rAboveYou, Position: 8, Name: "Seniors"},
		{ID: rStaff, Position: 0, Name: "Staff"},
	}
	for i := range roles {
		roles[i].GuildID = discordtest.GuildID
		h.client.Caches.AddRole(roles[i])
	}
	h.db.setRewards(reward{rLow, 5}, reward{rLow2, 5}, reward{rMid, 10}, reward{rGone, 15}, reward{rTop, 20},
		reward{rHigh, 30}, reward{rManaged, 40})
	return h
}

// staffViewer is a staff member holding rViewer and rStaff, with Manage Roles.
func staffViewer() webapi.Viewer {
	return webapi.Viewer{UserID: staffUser, Name: "staff", Member: core.Member{
		UserID: staffUser, RoleIDs: []snowflake.ID{rViewer, rStaff}, Permissions: discord.PermissionManageRoles,
		GuildOwnerID: owner,
	}}
}

// ownerViewer is the server's owner, without roles.
func ownerViewer() webapi.Viewer {
	return webapi.Viewer{UserID: owner, Name: "owner", Member: core.Member{UserID: owner, GuildOwnerID: owner}}
}

// sectionCall is one request to the section.
type sectionCall struct {
	method, pattern string
	vars            map[string]string
	body            any
	viewer          webapi.Viewer
	printer         *i18n.Printer   // the request's locale; English when nil
	ctx             context.Context //nolint:containedctx // the request's; t.Context() when nil
	query           string          // the URL's query, without "?"
}

// serve sends c to its endpoint, as the dashboard would once its gate passed, and returns the
// recorder (a *webapi.Error written as the dashboard writes it) and the audit summary.
func (h *harness) serve(t *testing.T, c sectionCall) (*httptest.ResponseRecorder, string) {
	t.Helper()
	ep := endpoint(t, h.m, c.method, c.pattern)
	return serveEndpoint(t, ep, c)
}

// endpoint is m's endpoint method pattern.
func endpoint(t *testing.T, m *Module, method, pattern string) webapi.Endpoint {
	t.Helper()
	s, err := webapi.Collect(m)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == pattern && ep.Method == method })
	if i < 0 {
		t.Fatalf("no endpoint %s %s", method, pattern)
	}
	return s.Endpoints[i]
}

func serveEndpoint(t *testing.T, ep webapi.Endpoint, c sectionCall) (*httptest.ResponseRecorder, string) {
	t.Helper()
	body := []byte{}
	if c.body != nil {
		var err error
		if body, err = json.Marshal(c.body); err != nil {
			t.Fatal(err)
		}
	}
	ctx := c.ctx
	if ctx == nil {
		ctx = t.Context()
	}
	r := httptest.NewRequestWithContext(ctx, c.method, "/x?"+c.query, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), c.viewer))
	r = r.WithContext(ctx)
	for k, v := range c.vars {
		r.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	if err := ep.Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			t.Fatalf("%s %s: %v", c.method, c.pattern, err)
		}
		p := c.printer
		if p == nil {
			p = i18ntest.Catalog(t).Printer()
		}
		webapi.WriteError(rec, p, ae, "")
	}
	return rec, summary()
}

func decodeAs[T any](t *testing.T, rec *httptest.ResponseRecorder, want int) T {
	t.Helper()
	var v T
	if rec.Code != want {
		t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return v
}

// refusedField is rec's 422 validation problem: its field and code.
func refusedField(t *testing.T, rec *httptest.ResponseRecorder) webapi.FieldError {
	t.Helper()
	env := decodeAs[webapi.Envelope](t, rec, http.StatusUnprocessableEntity)
	if env.Error.Code != webapi.CodeValidation || len(env.Error.Fields) != 1 || env.Error.Message != env.Error.Fields[0].Message {
		t.Fatalf("refusal %s", rec.Body)
	}
	return env.Error.Fields[0]
}

func roleVar(id snowflake.ID) map[string]string { return map[string]string{"role": id.String()} }

// rewardsText is a Rewards' rewards as "level role state name".
func rewardsText(rs Rewards) []string {
	out := make([]string, 0, len(rs.Rewards))
	for _, r := range rs.Rewards {
		out = append(out, fmt.Sprintf("%d %d %s %s", r.Level, r.Role, r.State, r.Name))
	}
	return out
}

// rolesText is a Rewards' roles as "role refusal level".
func rolesText(rs Rewards) []string {
	out := make([]string, 0, len(rs.Roles))
	for _, r := range rs.Roles {
		out = append(out, fmt.Sprintf("%d %s %d", r.ID, r.Refusal, r.Level))
	}
	return out
}

// TestRewardsList: the rewards by level with their states (ok, above the bot, managed, deleted);
// the roles highest first, @everyone left out, each with the viewer's refusal; the mode.
func TestRewardsList(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathRewards, viewer: staffViewer()})
	got := decodeAs[Rewards](t, rec, http.StatusOK)
	want := []string{
		fmt.Sprintf("5 %d ok ", rLow), fmt.Sprintf("5 %d ok ", rLow2), fmt.Sprintf("10 %d ok ", rMid),
		fmt.Sprintf("15 %d deleted ", rGone), fmt.Sprintf("20 %d ok ", rTop), fmt.Sprintf("30 %d above_bot ", rHigh),
		fmt.Sprintf("40 %d managed ", rManaged),
	}
	if !slices.Equal(rewardsText(got), want) {
		t.Errorf("rewards\n%q\nwant\n%q", rewardsText(got), want)
	}
	wantRoles := []string{
		fmt.Sprintf("%d above_bot 30", rHigh), fmt.Sprintf("%d above_bot 0", botRole),
		fmt.Sprintf("%d above_you 0", rAboveYou), fmt.Sprintf("%d above_you 0", rViewer),
		fmt.Sprintf("%d  0", rFree), fmt.Sprintf("%d managed 40", rManaged),
		fmt.Sprintf("%d rewarded 20", rTop), fmt.Sprintf("%d rewarded 10", rMid),
		fmt.Sprintf("%d rewarded 5", rLow2), fmt.Sprintf("%d rewarded 5", rLow),
		fmt.Sprintf("%d  0", quiet), fmt.Sprintf("%d  0", plain), fmt.Sprintf("%d  0", rStaff), // position 0, by ID
	}
	if !slices.Equal(rolesText(got), wantRoles) {
		t.Errorf("roles\n%q\nwant\n%q", rolesText(got), wantRoles)
	}
	if got.Mode != "stack" || got.Syncs != SyncsOff || got.Outbox != (Outbox{}) {
		t.Errorf("mode %q, syncs %q, outbox %+v", got.Mode, got.Syncs, got.Outbox)
	}
	if i := slices.IndexFunc(got.Roles, func(r RewardRole) bool { return r.ID == rFree }); got.Roles[i].Name != "Free" || got.Roles[i].Color != 0xabcdef {
		t.Errorf("role %+v", got.Roles[i])
	}

	// The owner is above every role; the mode follows the setting.
	h.set.Change(func(s *Settings) { s.RewardMode = RewardReplace })
	rec, _ = h.serve(t, sectionCall{method: http.MethodGet, pattern: PathRewards, viewer: ownerViewer()})
	got = decodeAs[Rewards](t, rec, http.StatusOK)
	if r := got.Roles[slices.IndexFunc(got.Roles, func(r RewardRole) bool { return r.ID == rAboveYou })]; r.Refusal != RefusalNone || got.Mode != "replace" {
		t.Errorf("owner: %+v, mode %q", r, got.Mode)
	}
}

// TestRewardsNotCached: before the guild and the bot's member are cached, every route answers
// 503 discord_unavailable and changes nothing.
func TestRewardsNotCached(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), time.Now, maxHeld)
	for _, c := range []sectionCall{
		{method: http.MethodGet, pattern: PathRewards},
		{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: 5, Role: rFree}},
	} {
		c.viewer = staffViewer()
		rec, _ := h.serve(t, c)
		if env := decodeAs[webapi.Envelope](t, rec, http.StatusServiceUnavailable); env.Error.Code != webapi.CodeDiscordUnavailable {
			t.Errorf("%s: %s", c.method, rec.Body)
		}
	}
	if rs, _ := h.roles.rewards(t.Context()); len(rs) != 0 {
		t.Errorf("rewards %v", rs)
	}
}

// TestRewardsAdd: a reward added answers the new rewards and is audited; each refusal names its
// field: the level's range, @everyone, a role not in the server, managed, above the bot, above
// the viewer (not for the owner), already rewarded, the cap.
func TestRewardsAdd(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	rec, summary := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: 12, Role: rFree}, viewer: staffViewer()})
	got := decodeAs[Rewards](t, rec, http.StatusOK)
	if i := slices.IndexFunc(got.Rewards, func(r Reward) bool { return r.Role == rFree }); i != 3 || got.Rewards[i].Level != 12 || got.Rewards[i].State != StateOK {
		t.Errorf("rewards after add %q", rewardsText(got))
	}
	if want := fmt.Sprintf("reward: level 12 @Free (%d)", rFree); summary != want {
		t.Errorf("summary %q, want %q", summary, want)
	}
	if r := got.Roles[slices.IndexFunc(got.Roles, func(r RewardRole) bool { return r.ID == rFree })]; r.Refusal != RefusalRewarded || r.Level != 12 {
		t.Errorf("role after add %+v", r)
	}

	english := i18ntest.Catalog(t).Printer()
	for _, tt := range []struct {
		name   string
		req    AddReward
		viewer webapi.Viewer
		field  string
		msg    core.Msg
	}{
		{"level 0", AddReward{Level: 0, Role: rAboveYou}, staffViewer(), "level", msgRewardLevel(MaxRewardLevel)},
		{"level past the curve", AddReward{Level: MaxLevel + 1, Role: rAboveYou}, staffViewer(), "level", msgRewardLevel(MaxRewardLevel)},
		{"@everyone", AddReward{Level: 3, Role: discordtest.GuildID}, ownerViewer(), "role", msgRewardEveryone()},
		{"deleted", AddReward{Level: 3, Role: rGone + 100}, ownerViewer(), "role", msgRewardUnknownRole()},
		{"no role", AddReward{Level: 3}, ownerViewer(), "role", msgRewardUnknownRole()},
		{"managed", AddReward{Level: 3, Role: rManaged}, ownerViewer(), "role", msgRewardManaged()},
		{"above the bot", AddReward{Level: 3, Role: rHigh}, ownerViewer(), "role", msgRewardAboveBot()},
		{"the bot's own", AddReward{Level: 3, Role: botRole}, ownerViewer(), "role", msgRewardAboveBot()},
		{"above the viewer", AddReward{Level: 3, Role: rAboveYou}, staffViewer(), "role", msgRewardAboveYou()},
		{"the viewer's own", AddReward{Level: 3, Role: rViewer}, staffViewer(), "role", msgRewardAboveYou()},
		{"rewarded", AddReward{Level: 3, Role: rLow2}, staffViewer(), "role", msgRewardDuplicate(5)},
	} {
		refused, summary := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathRewards, body: tt.req, viewer: tt.viewer})
		f := refusedField(t, refused)
		if f.Field != tt.field || f.Code != string(tt.msg.ID) || f.Message != english.Text(tt.msg) || summary != "" {
			t.Errorf("%s: %+v, summary %q", tt.name, f, summary)
		}
	}

	// The owner may add a role above their own highest (they have none) and the most rewards.
	rec, _ = h.serve(t, sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: MaxLevel, Role: rAboveYou}, viewer: ownerViewer()})
	decodeAs[Rewards](t, rec, http.StatusOK)
	fill := make([]reward, 0, MaxRewards)
	for i := range MaxRewards {
		fill = append(fill, reward{role: snowflake.ID(1215000000000001000 + i), level: 1 + i%MaxLevel})
	}
	h.db.setRewards(fill...)
	rec, _ = h.serve(t, sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: 2, Role: rFree}, viewer: ownerViewer()})
	rec2, _ := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: 2, Role: rStaff}, viewer: ownerViewer()})
	for _, r := range []*httptest.ResponseRecorder{rec, rec2} {
		if f := refusedField(t, r); f.Field != "" || f.Code != string(msgRewardFull(0).ID) || f.Message != english.Text(msgRewardFull(MaxRewards)) {
			t.Errorf("full: %+v", f)
		}
	}
}

// TestRewardsRefusalPseudo: a refusal is in the request's language, an audit summary in the
// server's: in en-XA, nothing in English.
func TestRewardsRefusalPseudo(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.m.locales = i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}
	for _, req := range []AddReward{{Level: 0, Role: rFree}, {Level: 3, Role: rHigh}, {Level: 3, Role: rLow}} {
		rec, _ := h.serve(t, sectionCall{
			method: http.MethodPost, pattern: PathRewards, body: req, viewer: staffViewer(), printer: i18ntest.Pseudo(t),
		})
		f := refusedField(t, rec)
		if !strings.ContainsRune(f.Message, '⟦') {
			t.Errorf("%+v: %q not rendered by the pseudo-locale", req, f.Message)
		}
		i18ntest.NoEnglish(t, f.Message)
	}
	_, added := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: 3, Role: rFree}, viewer: staffViewer()})
	_, removed := h.serve(t, sectionCall{method: http.MethodDelete, pattern: PathReward, vars: roleVar(rFree), viewer: staffViewer()})
	for _, summary := range []string{added, removed} {
		if !strings.ContainsRune(summary, '⟦') || !strings.Contains(summary, "@Free") {
			t.Errorf("summary %q not rendered by the pseudo-locale", summary)
		}
		i18ntest.NoEnglish(t, strings.ReplaceAll(summary, "@Free", ""))
	}
	h.set.Change(func(s *Settings) { s.RewardRoles = true })
	if _, resynced := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{}, viewer: staffViewer()}); !strings.ContainsRune(resynced, '⟦') {
		t.Errorf("resync summary %q not rendered by the pseudo-locale", resynced)
	} else {
		i18ntest.NoEnglish(t, resynced)
	}
	if _, one := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{Member: member1}, viewer: staffViewer()}); !strings.ContainsRune(one, '⟦') {
		t.Errorf("member resync summary %q not rendered by the pseudo-locale", one)
	} else {
		i18ntest.NoEnglish(t, strings.ReplaceAll(one, member1.String(), ""))
	}
}

// TestRewardsRemove: a reward removed answers the rest and is audited, a deleted role's by ID; a
// role without one, or an ID that isn't one, is 404 and audits nothing.
func TestRewardsRemove(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	rec, summary := h.serve(t, sectionCall{method: http.MethodDelete, pattern: PathReward, vars: roleVar(rFree), viewer: staffViewer()})
	if env := decodeAs[webapi.Envelope](t, rec, http.StatusNotFound); env.Error.Code != webapi.CodeNotFound || summary != "" {
		t.Errorf("absent: %s, %q", rec.Body, summary)
	}
	h.client.Caches.AddRole(discord.Role{GuildID: discordtest.GuildID, ID: rMid, Position: 3, Name: "Regular"})
	rec, summary = h.serve(t, sectionCall{method: http.MethodDelete, pattern: PathReward, vars: roleVar(rMid), viewer: staffViewer()})
	got := decodeAs[Rewards](t, rec, http.StatusOK)
	if slices.ContainsFunc(got.Rewards, func(r Reward) bool { return r.Role == rMid }) || len(got.Rewards) != 6 {
		t.Errorf("after remove %q", rewardsText(got))
	}
	if want := fmt.Sprintf("reward removed: @Regular (%d)", rMid); summary != want {
		t.Errorf("summary %q, want %q", summary, want)
	}
	// Above the viewer, the bot, managed or deleted: removed all the same.
	for _, id := range []snowflake.ID{rHigh, rManaged, rGone} {
		rec, summary = h.serve(t, sectionCall{method: http.MethodDelete, pattern: PathReward, vars: roleVar(id), viewer: staffViewer()})
		decodeAs[Rewards](t, rec, http.StatusOK)
		if id == rGone && summary != "reward removed: "+rGone.String() {
			t.Errorf("deleted summary %q", summary)
		}
	}
	for _, bad := range []string{"0", "-1", "+1", "x", "99999999999999999999999"} {
		rec, _ = h.serve(t, sectionCall{method: http.MethodDelete, pattern: PathReward, vars: map[string]string{"role": bad}, viewer: staffViewer()})
		decodeAs[webapi.Envelope](t, rec, http.StatusNotFound)
	}
}

// TestResyncRoute: POST /resync queues a full sync for each member whose XP reaches the lowest
// reward (merging into a level-up already queued), wakes rolesync, is audited in the server's
// language and answers the count and the outbox, which GET shows too, with whether syncs run.
// TestResyncMemberRoute: POST /resync with a member (the member page's Resync roles) queues that
// member alone whatever their XP, as `levels resync --member` does, counted 1 by GET ?member= as by
// the CLI; audited with the member's ID. A bad ?member= is 400.
func TestResyncMemberRoute(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.db.setXP(member1, Cum(30))
	h.db.setXP(member2, 0) // below every reward: still queued
	h.set.Change(func(s *Settings) { s.RewardRoles = true })
	rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathResync, query: "member=" + member2.String(), viewer: staffViewer()})
	if got := decodeAs[ResyncPreview](t, rec, http.StatusOK); got.Members != 1 {
		t.Errorf("preview %+v, want 1", got)
	}
	rec, summary := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{Member: member2}, viewer: staffViewer()})
	if got := decodeAs[Resynced](t, rec, http.StatusOK); got.Queued != 1 || got.Outbox != (Outbox{Due: 1}) {
		t.Errorf("resynced %+v", got)
	}
	if want := "role sync: member " + member2.String(); summary != want {
		t.Errorf("summary %q, want %q", summary, want)
	}
	if s, ok := h.db.sync(member2); !ok || !s.full {
		t.Errorf("member 2: %+v, %v", s, ok)
	}
	if _, ok := h.db.sync(member1); ok {
		t.Error("another member queued")
	}
	for _, q := range []string{"member=x", "member=0", "member=%2B1", "member=1&member=2", "other=1"} {
		rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathResync, query: q, viewer: staffViewer()})
		if env := decodeAs[webapi.Envelope](t, rec, http.StatusBadRequest); env.Error.Code != webapi.CodeBadRequest {
			t.Errorf("%s: %s", q, rec.Body)
		}
	}
}

func TestResyncRoute(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.db.setXP(member1, Cum(5))   // the lowest reward
	h.db.setXP(member2, Cum(30))  // past several
	h.db.setXP(member3, Cum(5)-1) // below every reward
	h.db.merge(member2, false, 3) // a level-up already queued
	rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathResync, viewer: staffViewer()})
	if got := decodeAs[ResyncPreview](t, rec, http.StatusOK); got.Members != 2 || got.Syncs != SyncsOff {
		t.Errorf("preview %+v, want the 2 members resync queues, dropped", got)
	}
	h.set.Change(func(s *Settings) { s.RewardRoles = true })
	rec, summary := h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{}, viewer: staffViewer()})
	got := decodeAs[Resynced](t, rec, http.StatusOK)
	if got.Queued != 2 || got.Outbox != (Outbox{Due: 2}) {
		t.Errorf("resynced %+v", got)
	}
	if summary != "role sync: 2 members" {
		t.Errorf("summary %q", summary)
	}
	for _, u := range []snowflake.ID{member1, member2} {
		if s, ok := h.db.sync(u); !ok || !s.full {
			t.Errorf("member %d: %+v, %v", u, s, ok)
		}
	}
	if _, ok := h.db.sync(member3); ok {
		t.Error("member below every reward queued")
	}
	select {
	case <-h.m.syncWake:
	default:
		t.Error("rolesync not woken")
	}
	rec, _ = h.serve(t, sectionCall{method: http.MethodGet, pattern: PathRewards, viewer: staffViewer()})
	if list := decodeAs[Rewards](t, rec, http.StatusOK); list.Outbox != (Outbox{Due: 2}) || list.Syncs != SyncsOn {
		t.Errorf("rewards outbox %+v, syncs %q", list.Outbox, list.Syncs)
	}
	h.m.EnterShadow()
	rec, _ = h.serve(t, sectionCall{method: http.MethodGet, pattern: PathRewards, viewer: staffViewer()})
	if list := decodeAs[Rewards](t, rec, http.StatusOK); list.Syncs != SyncsShadow {
		t.Errorf("syncs in module Shadow %q, want shadow", list.Syncs)
	}
	// No rewards: nothing to queue.
	h.db.setRewards()
	rec, _ = h.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{}, viewer: staffViewer()})
	if got := decodeAs[Resynced](t, rec, http.StatusOK); got.Queued != 0 {
		t.Errorf("without rewards %+v", got)
	}
}

// TestSectionCaps: the section is every staff member's (dashboard.use) to read; adding and
// removing are levels.rewards, a member's XP levels.xp, the cards' look levels.cards, the Amari import levels.import. The dashboard enforces both (ADR 0018 §8).
func TestSectionCaps(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(newSectionHarness(t).m)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(s.Endpoints))
	for _, ep := range s.Endpoints {
		got = append(got, ep.Method+" "+ep.Path+" "+string(ep.Cap)+" "+ep.Kind.String())
	}
	want := []string{
		"GET /rewards dashboard.use read", "POST /rewards levels.rewards change", "DELETE /rewards/{role} levels.rewards change",
		"GET /resync levels.rewards read", "POST /resync levels.rewards change", "GET /leaderboard dashboard.use read", "GET /members/{user} dashboard.use read", "POST /members/{user}/xp levels.xp change",
		"GET /cards levels.cards read", "POST /cards levels.cards change", "POST /cards/image levels.cards change",
		"DELETE /cards/image levels.cards change", "GET /cards/preview levels.cards read",
		"POST /import/dry-run levels.import query", "POST /import levels.import change", "GET /import levels.import read",
	}
	if s.Name != "levels" || s.Cap != webapi.CapUse || s.Title.English() != "Levels" || !slices.Equal(got, want) {
		t.Errorf("section %s %s %q, endpoints %q, want %q", s.Name, s.Cap, s.Title.English(), got, want)
	}
	if MaxRewardLevel != MaxLevel {
		t.Errorf("MaxRewardLevel %d, MaxLevel %d", MaxRewardLevel, MaxLevel)
	}
}

// gated serves c as the dashboard does: the viewer's capabilities from the real access service
// over a document whose Staff is rStaff, the section's capability and the route's checked first,
// 403 missing_capability without either (ADR 0018 §8).
func gated(t *testing.T, h *harness, acc *accesstest.Access, c sectionCall) *httptest.ResponseRecorder {
	t.Helper()
	ep := endpoint(t, h.m, c.method, c.pattern)
	c.viewer.Caps = acc.Caps(c.viewer.Member)
	for _, need := range []core.CapID{h.m.Cap(), ep.Cap} {
		if !c.viewer.Can(need) {
			label, _ := acc.Label(need)
			rec := httptest.NewRecorder()
			webapi.WriteError(rec, i18ntest.Catalog(t).Printer(), webapi.ErrMissingCapability(need, label), "")
			return rec
		}
	}
	rec, _ := serveEndpoint(t, ep, c)
	return rec
}

// TestRewardsAuthorisation: with the module's declarations and the default grants, every staff
// member reads the rewards; adding and removing need levels.rewards, which takes Manage Roles
// besides Staff (required); a member outside Staff gets nothing, Manage Roles or not; the owner
// everything.
func TestRewardsAuthorisation(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.set.Change(func(s *Settings) { s.RewardRoles = true }) // a resync is refused while off
	acc := accesstest.New(t, accesstest.Roles([]snowflake.ID{rStaff}, nil), accesstest.Declaring("levels", Capabilities(), nil))
	noManage := staffViewer()
	noManage.Member.Permissions = 0
	outsider := webapi.Viewer{UserID: memberUser, Member: core.Member{
		UserID: memberUser, RoleIDs: []snowflake.ID{rViewer}, Permissions: discord.PermissionManageRoles, GuildOwnerID: owner,
	}}
	get := sectionCall{method: http.MethodGet, pattern: PathRewards}
	add := sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: 3, Role: rFree}}
	del := sectionCall{method: http.MethodDelete, pattern: PathReward, vars: roleVar(rLow)}
	resync := sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{}}
	preview := sectionCall{method: http.MethodGet, pattern: PathResync}
	resyncOne := sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{Member: member1}}
	for _, tt := range []struct {
		name   string
		viewer webapi.Viewer
		call   sectionCall
		want   int
		cap    string
	}{
		{"staff reads", noManage, get, http.StatusOK, ""},
		{"staff without Manage Roles adds", noManage, add, http.StatusForbidden, "levels.rewards"},
		{"staff without Manage Roles removes", noManage, del, http.StatusForbidden, "levels.rewards"},
		{"staff without Manage Roles resyncs", noManage, resync, http.StatusForbidden, "levels.rewards"},
		{"staff without Manage Roles resyncs a member", noManage, resyncOne, http.StatusForbidden, "levels.rewards"},
		{"outsider resyncs a member", outsider, resyncOne, http.StatusForbidden, "dashboard.use"},
		{"staff with Manage Roles resyncs a member", staffViewer(), resyncOne, http.StatusOK, ""},
		{"outsider resyncs", outsider, resync, http.StatusForbidden, "dashboard.use"},
		{"staff without Manage Roles counts a resync", noManage, preview, http.StatusForbidden, "levels.rewards"},
		{"staff with Manage Roles counts a resync", staffViewer(), preview, http.StatusOK, ""},
		{"staff with Manage Roles resyncs", staffViewer(), resync, http.StatusOK, ""},
		{"outsider reads", outsider, get, http.StatusForbidden, "dashboard.use"},
		{"outsider adds", outsider, add, http.StatusForbidden, "dashboard.use"},
		{"outsider removes", outsider, del, http.StatusForbidden, "dashboard.use"},
		{"staff with Manage Roles adds", staffViewer(), add, http.StatusOK, ""},
		{"staff with Manage Roles removes", staffViewer(), del, http.StatusOK, ""},
		{"owner adds", ownerViewer(), sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Level: 4, Role: rAboveYou}}, http.StatusOK, ""},
	} {
		c := tt.call
		c.viewer = tt.viewer
		rec := gated(t, h, acc, c)
		if rec.Code != tt.want {
			t.Errorf("%s: %d, want %d: %s", tt.name, rec.Code, tt.want, rec.Body)
			continue
		}
		if tt.cap != "" && !strings.Contains(rec.Body.String(), `"code":"missing_capability"`) ||
			tt.cap != "" && !strings.Contains(rec.Body.String(), `"data":{"capability":"`+tt.cap+`"}`) {
			t.Errorf("%s: %s", tt.name, rec.Body)
		}
	}
}

// TestRewardsStore: against Postgres, an addition refused for a role rewarded already (with its
// level) and past the limit, concurrent additions at the limit letting exactly one in, and a
// removal reporting whether there was a reward.
func TestRewardsStore(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	p := pgRoles{pool: pool, guild: g}
	ctx := t.Context()
	if out, err := p.addReward(ctx, rLow, 5, 3); err != nil || out != (addOutcome{}) {
		t.Fatalf("add: %+v, %v", out, err)
	}
	if out, err := p.addReward(ctx, rLow, 9, 3); err != nil || out != (addOutcome{existing: 5}) {
		t.Errorf("duplicate: %+v, %v", out, err)
	}
	addReward(t, pool, g+1, rMid, 7) // another guild's counts for nothing
	if out, err := p.addReward(ctx, rMid, 10, 3); err != nil || out != (addOutcome{}) {
		t.Errorf("same role in another guild: %+v, %v", out, err)
	}
	// Two additions racing for the last slot: one lands, one is refused full.
	var (
		wg   sync.WaitGroup
		outs [2]addOutcome
		errs [2]error
	)
	for i, role := range []snowflake.ID{rTop, rHigh} {
		wg.Go(func() { outs[i], errs[i] = p.addReward(context.WithoutCancel(ctx), role, 20, 3) })
	}
	wg.Wait()
	if errors.Join(errs[:]...) != nil || outs[0].full == outs[1].full {
		t.Errorf("race: %+v, %v", outs, errs)
	}
	got, err := p.rewards(ctx)
	if err != nil || len(got) != 3 {
		t.Errorf("rewards %v, %v", got, err)
	}
	if ok, err := p.removeReward(ctx, rLow); err != nil || !ok {
		t.Errorf("remove: %v, %v", ok, err)
	}
	if ok, err := p.removeReward(ctx, rLow); err != nil || ok {
		t.Errorf("remove again: %v, %v", ok, err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM level_roles WHERE guild_id = $1`, int64(g+1)).Scan(&n); err != nil || n != 1 {
		t.Errorf("other guild's rewards %d, %v", n, err)
	}

	// The dashboard's resync is the CLI's: members in the server at or past the lowest reward
	// (level 10 now), and the outbox counts what waits.
	putXP(t, pool, g, member1, Cum(10), false)
	putXP(t, pool, g, member2, Cum(10), true) // left
	putXP(t, pool, g, member3, Cum(10)-1, false)
	if n, err := p.resyncCount(ctx, 0); err != nil || n != 1 {
		t.Errorf("resync count: %d, %v", n, err)
	}
	// One member: counted as the CLI queues them, whatever their XP.
	if n, err := p.resyncCount(ctx, member3); err != nil || n != 1 {
		t.Errorf("member count: %d, %v", n, err)
	}
	if n, err := Resync(ctx, pool, g, member3); err != nil || n != 1 {
		t.Errorf("CLI member resync: %d, %v", n, err)
	}
	exec(t, pool, `DELETE FROM level_role_syncs WHERE guild_id = $1`, int64(g))
	if queued, err := p.resync(ctx, 0); err != nil || queued != 1 {
		t.Errorf("resync: %d, %v", queued, err)
	}
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts)
		VALUES ($1, $2, NULL, now() + interval '1 hour', 1)`, int64(g), int64(member3)+1)
	if due, retrying, err := p.outbox(ctx); err != nil || due != 1 || retrying != 1 {
		t.Errorf("outbox: %d due, %d retrying, %v", due, retrying, err)
	}
}

// TestSectionOff: with levels Off (ADR 0032 §7) the rewards, the card's look and an import can be
// prepared with no job started; XP changes and role syncs are refused, and nothing is posted or
// changed on Discord.
func TestSectionOff(t *testing.T) {
	t.Parallel()
	h, pool := importHarness(t)
	h.set.Change(func(s *Settings) { s.RewardRoles = true })
	h.db.setXP(member1, Cum(5))
	h.m.EnterOff(t.Context())
	staff := func(method, pattern string, body any) sectionCall {
		return sectionCall{method: method, pattern: pattern, body: body, viewer: staffViewer()}
	}
	if rec, _ := h.serve(t, staff(http.MethodPost, PathRewards, AddReward{Role: rFree, Level: 7})); rec.Code != http.StatusOK {
		t.Errorf("add a reward: %d %s", rec.Code, rec.Body)
	}
	remove := staff(http.MethodDelete, PathReward, nil)
	remove.vars = map[string]string{"role": rLow.String()}
	if rec, _ := h.serve(t, remove); rec.Code != http.StatusOK {
		t.Errorf("remove a reward: %d %s", rec.Code, rec.Body)
	}
	rec, _ := h.serve(t, staff(http.MethodGet, PathRewards, nil))
	list := decodeAs[Rewards](t, rec, http.StatusOK)
	has := func(role snowflake.ID) bool {
		return slices.ContainsFunc(list.Rewards, func(r Reward) bool { return r.Role == role })
	}
	if list.Syncs != SyncsFeatureOff || !has(rFree) || has(rLow) {
		t.Errorf("rewards %+v", list)
	}
	rec, _ = h.serve(t, staff(http.MethodGet, PathResync, nil))
	if got := decodeAs[ResyncPreview](t, rec, http.StatusOK); got.Syncs != SyncsFeatureOff {
		t.Errorf("resync preview %+v", got)
	}
	rec, _ = h.serve(t, staff(http.MethodGet, PathCards, nil))
	cards := decodeAs[Cards](t, rec, http.StatusOK)
	rec, _ = h.serve(t, staff(http.MethodPost, PathCards, SaveCards{BaseVersion: cards.Version, Accent: "#112233", Background: cards.Background}))
	if got := decodeAs[Cards](t, rec, http.StatusOK); got.Accent != "#112233" {
		t.Errorf("cards %+v", got)
	}

	for name, c := range map[string]sectionCall{
		"resync": staff(http.MethodPost, PathResync, ResyncRequest{}),
		"xp":     h.adjust(member1, XPChange{Op: XPAdd, Amount: 100, Once: "a"}),
	} {
		rec, summary := h.serve(t, c)
		env := decodeAs[webapi.Envelope](t, rec, http.StatusUnprocessableEntity)
		if len(env.Error.Fields) != 1 || env.Error.Fields[0].Message != "Levels: Off." || summary != "" {
			t.Errorf("%s: %+v, summary %q", name, env, summary)
		}
	}
	if _, ok := h.db.sync(member1); ok {
		t.Error("a role sync queued")
	}

	body, ct := form(t, []byte(amariDoc(discordtest.GuildID, "", amari(0, 1655), amari(1, 40))))
	if rep := decodeAs[ImportReport](t, first(h.upload(t, PathImport, body, ct, nil)), http.StatusOK); !rep.Written {
		t.Errorf("import %+v", rep)
	}
	if n := len(allXP(t, pool, discordtest.GuildID)); n != 2 {
		t.Errorf("%d members imported, want 2", n)
	}
	if st := h.importState(t); st.Last == nil || st.Last.Marked {
		t.Errorf("import state %+v, want its leavers unmarked", st)
	}
	if calls, posts := h.rest.Calls(), h.posts.all(); len(calls) != 0 || len(posts) != 0 {
		t.Errorf("Discord calls %+v, posts %+v", calls, posts)
	}
}
