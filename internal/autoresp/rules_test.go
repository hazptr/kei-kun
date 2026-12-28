package autoresp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// wantRefusal fails the test unless err refuses exactly field with msg.
func wantRefusal(t *testing.T, err error, field string, msg core.Msg) {
	t.Helper()
	bad, ok := errors.AsType[webapi.Refusals](err)
	if !ok || len(bad) != 1 || bad[0].Field != field || bad[0].Msg.English() != msg.English() {
		t.Errorf("refusals %+v (%v), want %s: %s", bad, err, field, msg.English())
	}
}

func TestClean(t *testing.T) {
	t.Parallel()
	long := func(n int) string { return strings.Repeat("é", n) }
	ids := func(n int) []snowflake.ID {
		out := make([]snowflake.ID, n)
		for i := range out {
			out[i] = snowflake.ID(i + 1)
		}
		return out
	}
	for _, tt := range []struct {
		name   string
		modify func(in *RuleInput)
		fields []string // the ones refused
	}{
		{"valid", func(*RuleInput) {}, nil},
		{"name at the limit", func(in *RuleInput) { in.Name = long(MaxName) }, nil},
		{"name over", func(in *RuleInput) { in.Name = long(MaxName + 1) }, []string{fieldName}},
		{"name blank", func(in *RuleInput) { in.Name = " \t" }, []string{fieldName}},
		{"name with a line break", func(in *RuleInput) { in.Name = "a\nb" }, []string{fieldName}},
		{"type", func(in *RuleInput) { in.MatchType = "glob" }, []string{fieldMatchType}},
		{"pattern at the limit", func(in *RuleInput) { in.Pattern = long(MaxPattern) }, nil},
		{"pattern over", func(in *RuleInput) { in.Pattern = long(MaxPattern + 1) }, []string{fieldPattern}},
		{"pattern blank", func(in *RuleInput) { in.Pattern = " " }, []string{fieldPattern}},
		{"response at the limit", func(in *RuleInput) { in.Response = strings.Repeat("😀", MaxResponse/2) }, nil},
		{"response over in UTF-16", func(in *RuleInput) { in.Response = strings.Repeat("😀", MaxResponse/2) + "a" }, []string{fieldResponse}},
		{"response blank", func(in *RuleInput) { in.Response = "\n" }, []string{fieldResponse}},
		{"channels at the limit", func(in *RuleInput) { in.OnlyIn = ids(MaxChannels) }, nil},
		{"channels over", func(in *RuleInput) { in.OnlyIn, in.NotIn = ids(MaxChannels+1), ids(MaxChannels+1) }, []string{fieldOnlyIn, fieldNotIn}},
		{"channel 0", func(in *RuleInput) { in.NotIn = []snowflake.ID{0} }, []string{fieldNotIn}},
		{"roles at the limit", func(in *RuleInput) { in.NotForRoles = append(ids(MaxRoles), 1) }, nil},
		{"roles over", func(in *RuleInput) { in.NotForRoles = ids(MaxRoles + 1) }, []string{fieldNotFor}},
		{"role 0", func(in *RuleInput) { in.NotForRoles = []snowflake.ID{0} }, []string{fieldNotFor}},
		{"role @everyone", func(in *RuleInput) { in.NotForRoles = []snowflake.ID{modRole, discordtest.GuildID} }, []string{fieldNotFor}},
		{"cooldown of a day", func(in *RuleInput) { in.Cooldown = "24h" }, nil},
		{"cooldown over a day", func(in *RuleInput) { in.Cooldown = "24h1s" }, []string{fieldCooldown}},
		{"cooldown below a second", func(in *RuleInput) { in.Cooldown = "1500ms" }, []string{fieldCooldown}},
		{"cooldown negative", func(in *RuleInput) { in.Cooldown = "-1s" }, []string{fieldCooldown}},
		{"cooldown no duration", func(in *RuleInput) { in.Cooldown = "soon" }, []string{fieldCooldown}},
		{
			"all at once", func(in *RuleInput) { *in = RuleInput{Cooldown: "x"} },
			[]string{fieldName, fieldMatchType, fieldResponse, fieldCooldown},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := input("name", "pattern", "response")
			tt.modify(&in)
			_, bad := clean(&in, discordtest.GuildID)
			got := make([]string, 0, len(bad))
			for _, b := range bad {
				got = append(got, b.Field)
			}
			slices.Sort(got)
			slices.Sort(tt.fields)
			if !slices.Equal(got, tt.fields) {
				t.Errorf("refused %q, want %q", got, tt.fields)
			}
		})
	}
	in := input(" cafe\u0301\x00 ", " a\x00b ", "x\xff \n")
	in.OnlyIn = []snowflake.ID{3, 1, 3}
	f, bad := clean(&in, discordtest.GuildID)
	if len(bad) != 0 || f.Name != "caf\u00e9" || f.Pattern != " ab " || f.Response != "x\ufffd" || !slices.Equal(f.OnlyIn, []snowflake.ID{1, 3}) {
		t.Errorf("clean = %+v, %v", f, bad)
	}
}

// TestStore: every field is stored and read back, by whom, and the rules in use follow each
// change at once.
func TestStore(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	in := RuleInput{
		Name: "Install", MatchType: MatchRegex, Pattern: `install (\w+)`, IgnoreCase: true, Response: "See {1}",
		OnlyIn: []snowflake.ID{chanB, chanA}, NotIn: []snowflake.ID{threadA}, NotForRoles: []snowflake.ID{staffRole, modRole, staffRole},
		Reply: true, DeleteMessage: true, Cooldown: "1h30m",
		Enabled: true,
	}
	id := e.add(in)
	e.wantActive("after a create", "Install")
	r, _ := e.rule(id)
	want, _ := clean(&in, discordtest.GuildID)
	if fmt.Sprintf("%+v", r.fields) != fmt.Sprintf("%+v", want) || r.Cooldown != 90*time.Minute {
		t.Errorf("stored %+v, want %+v", r.fields, want)
	}
	if !slices.Equal(r.NotForRoles, []snowflake.ID{staffRole, modRole}) {
		t.Errorf("not for roles %v", r.NotForRoles)
	}
	if r.CreatedBy == nil || *r.CreatedBy != staffID || r.UpdatedBy != nil || r.Uses != 0 {
		t.Errorf("created %+v", r)
	}

	in.Name, in.MatchType, in.Pattern, in.OnlyIn, in.NotIn, in.NotForRoles = "Setup", MatchWord, "setup", nil, nil, nil
	if err := e.m.edit(ctx, modID, id, &in, r.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	e.wantActive("after an edit", "Setup")
	edited, _ := e.rule(id)
	if edited.UpdatedBy == nil || *edited.UpdatedBy != modID || !edited.UpdatedAt.After(r.UpdatedAt) || *edited.CreatedBy != staffID ||
		len(edited.OnlyIn)+len(edited.NotForRoles) != 0 || edited.Pattern != "setup" {
		t.Errorf("edited %+v", edited)
	}

	if err := e.m.setEnabled(ctx, modID, id, false, edited.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	e.wantActive("switched off")
	if off, _ := e.rule(id); off.Enabled || off.Pattern != "setup" {
		t.Errorf("switched off %+v", off)
	}
	if h := e.m.Health(ctx); h.Worst() != core.StateOK || healthtest.Figure(&h, "Active rules") != "0/1" {
		t.Errorf("health %+v", h)
	}

	if name, err := e.m.remove(ctx, modID, id); err != nil || name != "Setup" {
		t.Errorf("remove = %q, %v", name, err)
	}
	if _, ok := e.rule(id); ok {
		t.Error("rule still stored")
	}
	if _, err := e.m.remove(ctx, modID, id); !errors.Is(err, errGone) {
		t.Errorf("second remove: %v", err)
	}
	if err := e.m.edit(ctx, modID, id, &in, edited.UpdatedAt); !errors.Is(err, errGone) {
		t.Errorf("edit of a deleted rule: %v", err)
	}
}

// TestStoreStaleEdit: a change from an older version is refused and changes nothing; a use counted
// meanwhile is no change.
func TestStoreStaleEdit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	in := input("a", "a", "first")
	id := e.add(in)
	base := e.base(id)
	if err := addUse(ctx, e.pool, discordtest.GuildID, id); err != nil {
		t.Fatal(err)
	}
	in.Response = "second"
	if err := e.m.edit(ctx, staffID, id, &in, base); err != nil {
		t.Fatalf("an edit after a use: %v", err)
	}
	in.Response = "third"
	if err := e.m.edit(ctx, modID, id, &in, base); !errors.Is(err, errStale) {
		t.Errorf("edit from the old version: %v", err)
	}
	if err := e.m.setEnabled(ctx, modID, id, false, base); !errors.Is(err, errStale) {
		t.Errorf("switch from the old version: %v", err)
	}
	if r, _ := e.rule(id); r.Response != "second" || !r.Enabled || r.Uses != 1 {
		t.Errorf("rule %+v", r)
	}
	if e.m.stale.Load() {
		t.Error("a refusal marked the rules outdated")
	}
}

func TestStoreNameTaken(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("Help", "a", "x"))
	other := input("HELP", "b", "x")
	_, err := e.m.create(t.Context(), staffID, &other)
	wantRefusal(t, err, fieldName, msgNameTaken(core.Quoted("HELP")))
	id := e.add(input("other", "b", "x"))
	err = e.m.edit(t.Context(), staffID, id, &other, e.base(id))
	wantRefusal(t, err, fieldName, msgNameTaken(core.Quoted("HELP")))
	e.wantActive("after the refusals", "Help", "other")
}

// TestStoreRuleCap: the rules stop at MaxRules, creates at the same time included.
func TestStoreRuleCap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := db.InTx(t.Context(), e.pool, func(tx pgx.Tx) error {
		for i := range MaxRules - 1 {
			in := input(fmt.Sprint("r", i), "x", "x")
			f, _ := clean(&in, discordtest.GuildID)
			if _, err := insertRule(t.Context(), tx, discordtest.GuildID, &f, staffID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var (
		wg   sync.WaitGroup
		errs [4]error
	)
	for i := range errs {
		wg.Go(func() {
			in := input(fmt.Sprint("late", i), "x", "x")
			_, errs[i] = e.m.create(t.Context(), staffID, &in)
		})
	}
	wg.Wait()
	made := 0
	for _, err := range errs {
		if err == nil {
			made++
			continue
		}
		wantRefusal(t, err, "", msgRulesFull(MaxRules))
	}
	if made != 1 || len(e.active()) != MaxRules {
		t.Errorf("%d made, %d rules", made, len(e.active()))
	}
}

// TestStoreTotalInstructions: enabled regexes share maxTotalInsts; a disabled one, a literal, and
// a deleted one don't count.
func TestStoreTotalInstructions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	big := func(name string) RuleInput {
		in := input(name, "a{950}", "x")
		in.MatchType = MatchRegex
		return in
	}
	var first int64
	for i := range 10 {
		if id := e.add(big(fmt.Sprint("r", i))); i == 0 {
			first = id
		}
	}
	each := compiled(t, MatchRegex, "a{950}", false).insts
	full := msgRulesComplex(11*each, maxTotalInsts)
	eleventh := big("r10")
	_, err := e.m.create(ctx, staffID, &eleventh)
	wantRefusal(t, err, fieldPattern, full)

	eleventh.Enabled = false
	id := e.add(eleventh)
	wantRefusal(t, e.m.setEnabled(ctx, staffID, id, true, e.base(id)), fieldPattern, full)
	e.add(input("literal", "b", "x"))
	if err := e.m.setEnabled(ctx, staffID, first, true, e.base(first)); err != nil {
		t.Errorf("a rule counted twice: %v", err)
	}
	if err := e.m.setEnabled(ctx, staffID, first, false, e.base(first)); err != nil {
		t.Fatal(err)
	}
	if err := e.m.setEnabled(ctx, staffID, id, true, e.base(id)); err != nil {
		t.Errorf("with one switched off: %v", err)
	}
}

// TestReloadRetry: a change whose reload fails is saved, the step keeps the older rules and
// health says so until the rules job loads them.
func TestReloadRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("a", "alpha", "x"))
	read := e.m.reader
	e.m.reader = func(context.Context, func(db.DBTX) error) error { return errors.New("database down") }
	id := e.add(input("b", "beta", "x"))
	e.wantActive("after a failed reload", "a")
	if h := e.m.Health(t.Context()); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Latest changes not in use yet" {
		t.Errorf("health %+v", h)
	}
	if err := e.m.refresh(t.Context()); err != nil {
		t.Errorf("the job ended with %v", err)
	}
	e.wantActive("the job's retry failed", "a")
	e.m.reader = read
	if _, ok := e.rule(id); !ok {
		t.Error("the change wasn't saved")
	}
	if err := e.m.refresh(t.Context()); err != nil {
		t.Error(err)
	}
	e.wantActive("the job loaded them", "a", "b")
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health %+v", h)
	}
	// Current rules aren't read again.
	e.m.reader = func(context.Context, func(db.DBTX) error) error {
		t.Error("the job read current rules")
		return nil
	}
	_ = e.m.refresh(t.Context())
}

// TestInvalidRuleSkipped: a stored rule that no longer compiles is skipped and named; the others
// run.
func TestInvalidRuleSkipped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	bad := fields{Name: "broken", MatchType: MatchRegex, Pattern: "(", Response: "x", Enabled: true}
	if _, err := insertRule(t.Context(), e.pool, discordtest.GuildID, &bad, staffID); err != nil {
		t.Fatal(err)
	}
	e.add(input("fine", "a", "x"))
	e.wantActive("with a broken one", "fine")
	if h := e.m.Health(t.Context()); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "broken: Pattern not valid: skipped. Edit or switch it off" {
		t.Errorf("health %+v", h)
	}
}

// TestHealth: how many rules answer, those that don't, and the replies.
func TestHealth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(input("a", "alpha", "x"))
	off := input("off", "beta", "x")
	off.Enabled = false
	e.add(off)
	cases := []healthtest.Case{{Name: "one of two rules on", Health: e.m.Health(t.Context())}}
	reads := e.add(image("reads", "HTTP error 403", "x"))
	for _, r := range []struct {
		name  string
		state imagetext.State
	}{
		{"an image rule, reader running", imagetext.StateRunning},
		{"an image rule, no reader", imagetext.StateNotRunning},
		{"an image rule, old processor", imagetext.StateNoAVX2},
	} {
		e.images.state = r.state
		if err := e.m.load(t.Context()); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, healthtest.Case{Name: r.name, Health: e.m.Health(t.Context())})
	}
	e.resave(reads, logRule("reads", "HTTP error 403", "x"), "0s", true)
	e.images.state = imagetext.StateNotRunning
	cases = append(cases, healthtest.Case{Name: "a log rule, no reader", Health: e.m.Health(t.Context())})
	e.resave(reads, image("reads", "HTTP error 403", "x"), "0s", false)
	for i := range core.MaxListed + 2 {
		bad := fields{Name: fmt.Sprintf("broken %02d", i), MatchType: MatchRegex, Pattern: "(", Response: "x", Enabled: true}
		if _, err := insertRule(t.Context(), e.pool, discordtest.GuildID, &bad, staffID); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.m.load(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.m.stale.Store(true)
	e.m.deleteFails.Add(1)
	e.m.accessMisses.Add(3)
	cases = append(cases, healthtest.Case{Name: "broken rules", Health: e.m.Health(t.Context())})
	e.m.rules.Store(nil)
	e.m.reader = func(context.Context, func(db.DBTX) error) error { return errors.New("database down") }
	healthtest.Golden(t, append(cases, healthtest.Case{Name: "not loaded", Health: e.m.Health(t.Context())}))
}
