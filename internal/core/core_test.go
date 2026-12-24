package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/duration"
)

func TestOn(t *testing.T) {
	t.Parallel()
	s := &core.Subscriptions{}
	var got snowflake.ID
	core.On(s, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID },
		func(_ context.Context, e *events.GuildMessageDelete) error {
			got = e.MessageID
			return nil
		})
	core.On(s, nil, func(context.Context, *events.GuildMemberJoin) error { return nil })

	subs := s.List()
	if len(subs) != 2 {
		t.Fatalf("%d subscriptions, want 2", len(subs))
	}
	if subs[0].Event != reflect.TypeFor[*events.GuildMessageDelete]() || subs[1].Key != nil {
		t.Errorf("subscriptions = %+v", subs)
	}
	ev := &events.GuildMessageDelete{GenericGuildMessage: &events.GenericGuildMessage{ChannelID: 7, MessageID: 9}}
	if k := subs[0].Key(ev); k != 7 {
		t.Errorf("key = %d, want the channel", k)
	}
	if err := subs[0].Handle(t.Context(), ev); err != nil || got != 9 {
		t.Errorf("handle: %v, got %d", err, got)
	}
}

func TestEvery(t *testing.T) {
	t.Parallel()
	errRun := errors.New("run failed")
	tests := []struct {
		name    string
		failOn  int // run that fails; 0 never
		wantErr error
		runs    int
	}{
		{name: "runs now and again until ctx ends", runs: 3},
		{name: "an error ends Run", failOn: 2, wantErr: errRun, runs: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			runs := 0
			intervals := 0
			j := core.Every("tick", func() time.Duration {
				intervals++
				return time.Nanosecond
			}, func(context.Context) error {
				runs++
				if runs == tt.failOn {
					return errRun
				}
				if runs == 3 {
					cancel()
				}
				return nil
			})
			err := j.Run(ctx)
			if !errors.Is(err, tt.wantErr) || runs != tt.runs || j.Name != "tick" {
				t.Errorf("Run = %v after %d runs, want %v after %d", err, runs, tt.wantErr, tt.runs)
			}
			if intervals != tt.runs-1 {
				t.Errorf("interval read %d times for %d runs", intervals, runs)
			}
		})
	}
}

func TestEveryClampsInterval(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	ran := make(chan struct{}, 2)
	j := core.Every("tick", func() time.Duration { return 0 }, func(context.Context) error {
		ran <- struct{}{}
		return nil
	})
	done := make(chan error)
	go func() { done <- j.Run(ctx) }()
	<-ran
	cancel() // within the clamped second: a zero interval would have run again at once
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	if len(ran) != 0 {
		t.Errorf("ran again with a zero interval, want it clamped to a second")
	}
}

type settings struct{ n int }

func (s settings) Validate() error { return nil }

func TestFixed(t *testing.T) {
	t.Parallel()
	src := core.Fixed(settings{n: 3})
	if got := src.Current(); got.n != 3 {
		t.Errorf("Current = %+v", got)
	}
}

// TestOwnerOrAdmin: the owner (with or without Administrator) and Administrators pass;
// moderator permissions don't, nor anyone while the owner is unknown.
func TestOwnerOrAdmin(t *testing.T) {
	t.Parallel()
	const owner, user = snowflake.ID(10), snowflake.ID(20)
	moderator := discord.PermissionManageGuild | discord.PermissionBanMembers | discord.PermissionKickMembers |
		discord.PermissionModerateMembers | discord.PermissionManageMessages
	tests := []struct {
		name string
		m    core.Member
		want bool
	}{
		{"owner without permissions", core.Member{UserID: owner, GuildOwnerID: owner}, true},
		{"administrator", core.Member{UserID: user, GuildOwnerID: owner, Permissions: discord.PermissionAdministrator}, true},
		{"moderator permissions", core.Member{UserID: user, GuildOwnerID: owner, Permissions: moderator}, false},
		{"owner unknown", core.Member{UserID: user}, false},
		{"zero member", core.Member{}, false},
	}
	for _, tt := range tests {
		if got := tt.m.OwnerOrAdmin(); got != tt.want {
			t.Errorf("%s: OwnerOrAdmin = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestMemberFromCache: the owner comes from the cached guild and permissions from the cached
// roles; a guild or role the cache lacks is an error, so callers don't guess.
func TestMemberFromCache(t *testing.T) {
	t.Parallel()
	const (
		guild     = snowflake.ID(1)
		owner     = snowflake.ID(10)
		user      = snowflake.ID(20)
		adminRole = snowflake.ID(100)
		modRole   = snowflake.ID(101)
		unknown   = snowflake.ID(102)
	)
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guild, OwnerID: owner}})
	const everyone = discord.PermissionViewChannel | discord.PermissionSendMessages
	c.AddRole(discord.Role{ID: guild, GuildID: guild, Permissions: everyone})
	past, later := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	c.AddRole(discord.Role{ID: adminRole, GuildID: guild, Permissions: discord.PermissionAdministrator})
	c.AddRole(discord.Role{ID: modRole, GuildID: guild, Permissions: discord.PermissionBanMembers})
	tests := []struct {
		name    string
		guild   snowflake.ID
		user    snowflake.ID
		member  *discord.Member
		want    core.Member
		wantErr bool
	}{
		{"no member data", guild, user, nil, core.Member{UserID: user, GuildOwnerID: owner}, false},
		{
			"admin", guild, user, &discord.Member{RoleIDs: []snowflake.ID{adminRole}},
			core.Member{UserID: user, GuildOwnerID: owner, RoleIDs: []snowflake.ID{adminRole}, Permissions: discord.PermissionsAll},
			false,
		},
		{
			"moderator", guild, user, &discord.Member{RoleIDs: []snowflake.ID{modRole}},
			core.Member{UserID: user, GuildOwnerID: owner, RoleIDs: []snowflake.ID{modRole}, Permissions: discord.PermissionBanMembers | everyone},
			false,
		},
		{
			"timeout over", guild, user, &discord.Member{RoleIDs: []snowflake.ID{modRole}, CommunicationDisabledUntil: &past},
			core.Member{UserID: user, GuildOwnerID: owner, RoleIDs: []snowflake.ID{modRole}, Permissions: discord.PermissionBanMembers | everyone},
			false,
		},
		{
			"timed out", guild, user, &discord.Member{RoleIDs: []snowflake.ID{modRole}, CommunicationDisabledUntil: &later},
			core.Member{UserID: user, GuildOwnerID: owner, RoleIDs: []snowflake.ID{modRole}, Permissions: discord.PermissionViewChannel},
			false,
		},
		{
			"the owner timed out", guild, owner, &discord.Member{CommunicationDisabledUntil: &later},
			core.Member{UserID: owner, GuildOwnerID: owner, Permissions: discord.PermissionsAll},
			false,
		},
		{"guild not cached", 2, user, nil, core.Member{}, true},
		{"role not cached", guild, user, &discord.Member{RoleIDs: []snowflake.ID{modRole, unknown}}, core.Member{}, true},
	}
	for _, tt := range tests {
		got, err := core.MemberFromCache(c, tt.guild, tt.user, tt.member)
		if (err != nil) != tt.wantErr || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: MemberFromCache = %+v, %v; want %+v, error %v", tt.name, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestCanPostIn(t *testing.T) {
	t.Parallel()
	text := discord.InteractionChannel{MessageChannel: discord.GuildTextChannel{}}
	var th discord.GuildThread
	if err := json.Unmarshal([]byte(`{"id":"2","type":11,"guild_id":"1","parent_id":"3","name":"t"}`), &th); err != nil {
		t.Fatal(err)
	}
	thread := discord.InteractionChannel{MessageChannel: th}
	th.ThreadMetadata.Archived = true
	archived := discord.InteractionChannel{MessageChannel: th}
	th.ThreadMetadata.Locked = true
	locked := discord.InteractionChannel{MessageChannel: th}
	tests := []struct {
		name  string
		ch    discord.InteractionChannel
		perms discord.Permissions
		want  bool
	}{
		{"send in a channel", text, discord.PermissionSendMessages, true},
		{"no send in a channel", text, discord.PermissionSendMessagesInThreads, false},
		{"send in threads in a thread", thread, discord.PermissionSendMessagesInThreads, true},
		{"only send in a thread", thread, discord.PermissionSendMessages, false},
		{"an archived thread", archived, discord.PermissionSendMessagesInThreads, true},
		{"a locked thread", locked, discord.PermissionSendMessagesInThreads, false},
		{"a locked thread, managing it", locked, discord.PermissionSendMessagesInThreads | discord.PermissionManageThreads, true},
		{"a locked thread, managing it but not writing", locked, discord.PermissionManageThreads, false},
		{"a locked thread, administrator", locked, discord.PermissionAdministrator, true},
		{"administrator", thread, discord.PermissionAdministrator, true},
		{"no channel", discord.InteractionChannel{}, discord.PermissionAdministrator, false},
	}
	for _, tt := range tests {
		if got := core.CanPostIn(tt.ch, tt.perms); got != tt.want {
			t.Errorf("%s: CanPostIn = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestCheckRoles(t *testing.T) {
	t.Parallel()
	errs := core.CheckRoles("staff_roles", []snowflake.ID{1, 0, 1, 2})
	got := make([]core.FieldError, 0, len(errs))
	for _, err := range errs {
		var fe core.FieldError
		if !errors.As(err, &fe) {
			t.Fatalf("%v is not a FieldError", err)
		}
		got = append(got, fe)
	}
	want := []core.FieldError{
		core.ErrContainsZero("staff_roles"),
		core.ErrListedTwice("staff_roles", 1),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CheckRoles = %v, want %v", got, want)
	}
}

// TestFieldError is both English forms: Error with "key:", English with the key in the sentence;
// numbers in a plural or number placeholder grouped, durations in settings syntax.
func TestFieldError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err           core.FieldError
		want, english string
	}{
		{core.ErrAboveZero("dup_window"), "dup_window: must be above 0", "dup_window must be above 0"},
		{core.TextError("group-level"), "group-level", "group-level"},
		{core.TextError("100% {as} it is"), "100% {as} it is", "100% {as} it is"},
		{core.ErrText("count", "bad"), "count: bad", "count bad"},
		{
			core.ErrAboveZeroWhen("delete", "action", "softban"),
			"delete: must be above 0 when action is softban", "delete must be above 0 when action is softban",
		},
		{core.ErrNotChoice("mode", "a", "b", "c"), "mode: must be one of a, b, c", "mode must be one of a, b, c"},
		{core.ErrListNotID("ids", `x"y`), `ids: contains "x\"y", not an ID`, `ids contains "x\"y", not an ID`},
		{core.ErrBetween("span", 0, 7*duration.Day), "span: must be between 0 and 1w", "span must be between 0 and 1w"},
		{core.ErrBetween("n", 1, 2000), "n: must be between 1 and 2,000", "n must be between 1 and 2,000"},
		{core.ErrAtLeast("n", 10000), "n: must be at least 10,000", "n must be at least 10,000"},
		{core.ErrListedTwice("roles", 1<<62), "roles: lists 4611686018427387904 twice", "roles lists 4611686018427387904 twice"},
		{core.ErrTooLong("note", 1), "note: must be at most 1 character", "note must be at most 1 character"},
		{core.ErrTooLong("note", 2000), "note: must be at most 2,000 characters", "note must be at most 2,000 characters"},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.want {
			t.Errorf("Error() = %q, want %q", got, tt.want)
		}
		if got := tt.err.English(); got != tt.english {
			t.Errorf("English() = %q, want %q", got, tt.english)
		}
	}
}

// TestFieldErrorWithField: WithField moves the key and the message's subject together, so a
// qualified key shows in every form; a group-level TextError becomes an ErrText. A problem about
// no setting renders without a double space wherever the subject sits; the zero FieldError is
// empty.
func TestFieldErrorWithField(t *testing.T) {
	t.Parallel()
	fe := core.ErrAboveZero("count").WithField("grp.count")
	if !reflect.DeepEqual(fe, core.ErrAboveZero("grp.count")) {
		t.Errorf("WithField = %+v, want ErrAboveZero(grp.count)", fe)
	}
	if got, want := fe.Error(), "grp.count: must be above 0"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if got := core.TextError("bad").WithField("grp"); !reflect.DeepEqual(got, core.ErrText("grp", "bad")) {
		t.Errorf("TextError.WithField = %+v, want ErrText(grp, bad)", got)
	}
	middle := core.ErrAboveZeroWhen("", "mode", "b")
	tests := []struct {
		err          core.FieldError
		cli, english string
	}{
		{core.ErrUnset(""), "must be set", "must be set"},
		{core.FieldError{}, "", ""},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.cli {
			t.Errorf("Error() = %q, want %q", got, tt.cli)
		}
		if got := tt.err.English(); got != tt.english {
			t.Errorf("English() = %q, want %q", got, tt.english)
		}
	}
	reorder := func(m core.Msg) string {
		m.Pattern = "when {setting} is {value}, {field} must be above 0"
		return m.English()
	}
	if got, want := middle.Render(nil, reorder), "when mode is b, must be above 0"; got != want {
		t.Errorf("Render, subject in the middle = %q, want %q", got, want)
	}
}

// TestMsgEnglish: the pattern rendered in English with each argument kind as Msg.English says
// and numbers plain or localised as the placeholder says; a Literal and a broken pattern as
// they are written.
func TestMsgEnglish(t *testing.T) {
	t.Parallel()
	inner := core.Msg{ID: "core.inner", Pattern: "it''s {n}", Args: []core.Arg{{Name: "n", Value: 1}}}
	tests := []struct {
		msg  core.Msg
		want string
	}{
		{core.Literal("{x} it's '{y}' <t:1:R>"), "{x} it's '{y}' <t:1:R>"},
		{core.Msg{ID: "core.x", Pattern: "{a"}, "{a"},
		{core.Msg{ID: "core.x"}, "core.x"},
		{core.Msg{ID: "core.x", Pattern: "{n} {n, number} {n, plural, one {# item} other {# items}}", Args: []core.Arg{
			{Name: "n", Value: 1234},
		}}, "1234 1,234 1,234 items"},
		{core.Msg{ID: "core.x", Pattern: "{r} {v} {q} {d} {id} {m} {s} {missing}", Args: []core.Arg{
			{Name: "r", Value: core.KeyRef("k")},
			{Name: "v", Value: core.ValueRef("k", "a", "b")},
			{Name: "q", Value: core.Quoted(`x"y`)},
			{Name: "d", Value: 36 * time.Hour},
			{Name: "id", Value: snowflake.ID(1 << 62)},
			{Name: "m", Value: inner},
			{Name: "s", Value: "<@1>"},
		}}, `k a, b "x\"y" 1d12h 4611686018427387904 it's 1 <@1> {missing}`},
		{core.Msg{ID: "core.x", Pattern: "don't '{'x'}' {a, select, b {B} other {O}}", Args: []core.Arg{
			{Name: "a", Value: "b"},
		}}, "don't {x} B"},
	}
	for _, tt := range tests {
		if got := tt.msg.English(); got != tt.want {
			t.Errorf("%q: English() = %q, want %q", tt.msg.Pattern, got, tt.want)
		}
	}
}

func TestStrings(t *testing.T) {
	t.Parallel()
	got := []string{
		core.Pass.String(), core.Claim.String(), core.Drop.String(), core.Verdict(9).String(),
		core.StateOK.String(), core.StateDegraded.String(), core.StateDown.String(), core.State(9).String(),
	}
	want := "pass claim drop unknown ok degraded down unknown"
	if strings.Join(got, " ") != want {
		t.Errorf("strings = %v, want %s", got, want)
	}
}

// TestItemField: an item's and an item field's names, their parts back, and their setting.
func TestItemField(t *testing.T) {
	t.Parallel()
	if got := core.ItemField("escalation_steps", 2, "duration"); got != "escalation_steps.2.duration" {
		t.Errorf("ItemField = %q", got)
	}
	if got := core.Item("escalation_steps", 2); got != "escalation_steps.2" {
		t.Errorf("Item = %q", got)
	}
	tests := []struct {
		name, key, field string
		n                int
	}{
		{"steps.2.duration", "steps", "duration", 2},
		{"steps.10", "steps", "", 10},
	}
	for _, tt := range tests {
		key, n, field, ok := core.SplitItemField(tt.name)
		if !ok || key != tt.key || n != tt.n || field != tt.field {
			t.Errorf("SplitItemField(%q) = %q, %d, %q, %v", tt.name, key, n, field, ok)
		}
	}
	for _, bad := range []string{"steps", "steps.0.d", "steps.02", "steps.-1.d", "steps.x.d", ".1.d", "steps.1.", "a.1.b.c"} {
		if _, _, _, ok := core.SplitItemField(bad); ok {
			t.Errorf("SplitItemField(%q) ok", bad)
		}
	}
	for name, want := range map[string]string{"steps.2.duration": "steps", "steps.2": "steps", "wait": "wait", "": ""} {
		if got := core.SettingKey(name); got != want {
			t.Errorf("SettingKey(%q) = %q, want %q", name, got, want)
		}
	}
}
