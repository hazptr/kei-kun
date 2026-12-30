package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/modes"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// fakeFeature is a feature module with nothing to shadow or resume; it keeps the Discord access
// it was built on.
type fakeFeature struct {
	name string
	out  discordOut
}

func (f *fakeFeature) Name() string { return f.name }

// shadowFeature is a feature module with a Shadow mode.
type shadowFeature struct {
	fakeFeature
	entered bool
}

func (s *shadowFeature) EnterShadow() { s.entered = true }

// resumeFeature is a feature module with work to skip after a time it didn't run; Resume fails
// with err.
type resumeFeature struct {
	fakeFeature
	resumes int
	err     error
}

func (r *resumeFeature) Resume(context.Context) error {
	r.resumes++
	return r.err
}

// postLog records the posts and edits it is given, by channel.
type postLog struct {
	mu    sync.Mutex
	posts map[snowflake.ID][]logpost.Post
	edits int
}

func (p *postLog) Enqueue(_ context.Context, ch snowflake.ID, post logpost.Post) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.posts == nil {
		p.posts = map[snowflake.ID][]logpost.Post{}
	}
	p.posts[ch] = append(p.posts[ch], post)
}

func (p *postLog) EnqueueEdit(context.Context, snowflake.ID, logpost.Edit) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.edits++
}

func (p *postLog) EditNow(context.Context, snowflake.ID, snowflake.ID, discord.MessageUpdate) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.edits++
	return nil
}

// TestFeatureModes: featureBuild.feature builds a feature module as its mode says (ADR 0020 §1,
// §4): Off, or with settings problems, its stand-in without calling build; On on the bot's
// Discord access; Shadow on the write-refusing one, with EnterShadow, and a stand-in Down for a
// module without a Shadow; Resume when the last run was Off, Down or absent, and a failed
// Resume the stand-in Down, not saved.
func TestFeatureModes(t *testing.T) {
	t.Parallel()
	built := modes.Run{Module: "antispam", Mode: core.ModeOn, Built: true}
	notBuilt := modes.Run{Module: "antispam", Mode: core.ModeOn}
	off := modes.Run{Module: "antispam", Mode: core.ModeOff}
	for _, tt := range []struct {
		name       string
		mode       core.Mode
		problems   []core.FieldError
		kind       string // plain, shadow, resume
		last       *modes.Run
		resumeErr  error
		wantBuilt  bool
		wantHealth string // a stand-in's state and problems; "" for the module itself
		wantResume int
		wantErr    bool
	}{
		{name: "off", mode: core.ModeOff, kind: "plain", wantHealth: "ok "},
		{
			name: "off with problems", mode: core.ModeOff, kind: "plain",
			problems: []core.FieldError{core.ErrText("antispam.x", "bad")}, wantHealth: "ok ",
		},
		{
			name: "on with problems", mode: core.ModeOn, kind: "plain",
			problems: []core.FieldError{core.ErrText("antispam.x", "bad")}, wantHealth: "down antispam.x: bad",
		},
		{name: "on", mode: core.ModeOn, kind: "plain", wantBuilt: true},
		{name: "shadow", mode: core.ModeShadow, kind: "shadow", wantBuilt: true},
		{name: "shadow without one", mode: core.ModeShadow, kind: "plain", wantHealth: "ok ", wantErr: true},
		{name: "resume, never ran", mode: core.ModeOn, kind: "resume", wantBuilt: true, wantResume: 1},
		{name: "resume after off", mode: core.ModeOn, kind: "resume", last: &off, wantBuilt: true, wantResume: 1},
		{name: "resume after down", mode: core.ModeOn, kind: "resume", last: &notBuilt, wantBuilt: true, wantResume: 1},
		{name: "no resume after running", mode: core.ModeOn, kind: "resume", last: &built, wantBuilt: true},
		{
			name: "resume fails", mode: core.ModeOn, kind: "resume", resumeErr: errors.New("boom"),
			wantHealth: "down Couldn't start. The bot's log says why", wantResume: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			set := defaultSettings(t)
			set.modes = map[string]core.Mode{"antispam": tt.mode}
			var runs map[string]modes.Run
			if tt.last != nil {
				runs = map[string]modes.Run{"antispam": *tt.last}
			}
			client := discordtest.Client(&discordtest.Rest{})
			posts := &postLog{}
			b := newFeatureBuild(t.Context(), set, runs, discordOut{rest: client.Rest, noRetry: client.Rest, posts: posts}, time.Now(),
				testText(t), slog.New(slog.DiscardHandler))
			var made core.Module
			var resume *resumeFeature
			calls := 0
			f := b.feature("antispam", tt.problems, func(out discordOut) core.Module {
				calls++
				f := fakeFeature{name: "antispam", out: out}
				switch tt.kind {
				case "shadow":
					made = &shadowFeature{fakeFeature: f}
				case "resume":
					resume = &resumeFeature{fakeFeature: f, err: tt.resumeErr}
					made = resume
				default:
					made = &f
				}
				return made
			})
			m := f.module
			if b.built["antispam"] != tt.wantBuilt {
				t.Errorf("built %v, want %v", b.built["antispam"], tt.wantBuilt)
			}
			if (b.err != nil) != tt.wantErr {
				t.Errorf("err %v, want one: %v", b.err, tt.wantErr)
			}
			if tt.wantHealth != "" {
				r, isReporter := m.(core.Reporter)
				if !isReporter || m == made {
					t.Fatalf("module %T, want the stand-in", m)
				}
				if h := r.Health(t.Context()); h.Worst().String()+" "+healthtest.Problems(&h) != tt.wantHealth {
					t.Errorf("stand-in health %+v, want %q", h, tt.wantHealth)
				}
			} else if m != made {
				t.Errorf("module %T, want the built one", m)
			}
			if tt.mode == core.ModeOff || len(tt.problems) > 0 {
				if calls != 0 {
					t.Errorf("build called %d times", calls)
				}
				return
			}
			var got discordOut
			switch f := made.(type) {
			case *fakeFeature:
				got = f.out
			case *shadowFeature:
				got = f.out
				if !f.entered {
					t.Error("EnterShadow not called")
				}
			case *resumeFeature:
				got = f.out
			}
			_, shadowPosts := got.posts.(*modes.ShadowPoster)
			if shadowPosts != (tt.mode == core.ModeShadow) || (got.rest == client.Rest) == (tt.mode == core.ModeShadow) ||
				(got.noRetry == client.Rest) == (tt.mode == core.ModeShadow) {
				t.Errorf("Discord access %T %T %T for %s", got.rest, got.noRetry, got.posts, tt.mode)
			}
			if resume != nil && resume.resumes != tt.wantResume {
				t.Errorf("%d resumes, want %d", resume.resumes, tt.wantResume)
			}
			if b.resumed["antispam"] != (tt.resumeErr != nil) {
				t.Errorf("resume failure recorded %v", b.resumed["antispam"])
			}
		})
	}
}

// TestShadowDeclared: each feature module the real build makes implements core.Shadowable
// exactly when staticModules says it has a Shadow mode.
func TestShadowDeclared(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.CLISocket = "" // none
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, defaultSettings(t), testdb.Pool(t), i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]core.Module{}
	for _, m := range built.host.Modules() {
		byName[m.Name()] = m
	}
	for _, f := range features() {
		m, ok := byName[f.Name]
		if !ok {
			t.Errorf("feature module %s not registered", f.Name)
			continue
		}
		if _, shadowable := m.(core.Shadowable); shadowable != f.Shadow {
			t.Errorf("%s: Shadowable %v, declared %v", f.Name, shadowable, f.Shadow)
		}
	}
}

// TestAllOff: with every feature module Off the bot starts on core services; each feature
// module's row is OK, the permissions row's required set is the core services'
// alone (logpost's), and the invite still asks for every module's.
func TestAllOff(t *testing.T) {
	t.Parallel()
	set := defaultSettings(t)
	set.modes = allModes(core.ModeOff)
	pool := testdb.Pool(t)
	rows, _ := health(t, set, pool)
	for _, f := range features() {
		if h := rows[f.Name]; len(h.Problems) != 0 {
			t.Errorf("%s health = %+v", f.Name, h)
		}
	}
	if h := rows["permissions"]; len(h.Problems) != 1 || !strings.Contains(h.Problems[0].Fix.Invite, "&permissions=573242037365910&") {
		t.Errorf("permissions health = %+v", h)
	}

	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.CLISocket = "" // none
	built, err := buildHost(t.Context(), cfg, testGuild, set, pool, i18ntest.Catalog(t), discordtest.Client(&discordtest.Rest{}),
		readyGateway{}, boundGuard(t, testGuild), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	if err := built.host.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer stopHost(t, built.host, built.posts)
	if got := built.host.ActivePermissions(); got != logpost.Permissions {
		t.Errorf("required set %d, want logpost's alone (%d)", got, logpost.Permissions)
	}
	if got := built.host.Permissions(); got != requiredPermissions() {
		t.Errorf("invite set %d, want every module's (%d)", got, requiredPermissions())
	}
}

// TestAfterStart: once the host started, each feature module's run is saved (a failed Resume's
// excluded, so the next start retries it), keeping its start time while it runs the same, and
// the mod log gets one post naming each change with who saved it, a down module's left out until
// a start resumes it; a start with no change posts nothing.
func TestAfterStart(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	load(t, pool)
	set, _ := load(t, pool)
	doc, err := set.modulesGroup.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = set.modulesGroup.Write(t.Context(), settings.Actor{Via: settings.ViaDashboard, UserID: 42},
		settings.Patch{BaseVersion: doc.Version, Values: map[string]json.RawMessage{
			"antispam": json.RawMessage(`"shadow"`), "modlog": json.RawMessage(`"on"`), "tags": json.RawMessage(`"on"`),
		}}); err != nil {
		t.Fatal(err)
	}
	set, _ = load(t, pool)
	const modLog = snowflake.ID(1215000000000000054)
	set.shared = group[core.Shared]{src: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}})}
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err = modes.SaveRuns(t.Context(), pool, testGuild, []modes.Run{
		{Module: "antispam", Mode: core.ModeOn, Built: true, StartedAt: t0},
		{Module: "modlog", Mode: core.ModeOn, Built: true, StartedAt: t0},
	}); err != nil {
		t.Fatal(err)
	}
	runs, err := modes.Runs(t.Context(), pool, testGuild)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	pick := i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(core.Shared{}))
	start := func(runs map[string]modes.Run, failTags bool) *postLog {
		b := newFeatureBuild(t.Context(), set, runs, discordOut{}, now, testText(t), slog.New(slog.DiscardHandler))
		b.built["antispam"], b.built["modlog"] = true, true
		if failTags {
			b.resumed["tags"] = true
		} else {
			b.built["tags"] = true
		}
		posts := &postLog{}
		b.afterStart(t.Context(), pool, testGuild, posts, pick)
		return posts
	}
	posts := start(runs, true)

	got, err := modes.Runs(t.Context(), pool, testGuild)
	if err != nil {
		t.Fatal(err)
	}
	if r := got["antispam"]; r.Mode != core.ModeShadow || !r.Built || !r.StartedAt.Equal(now) {
		t.Errorf("antispam run %+v", r)
	}
	if r := got["modlog"]; r.Mode != core.ModeOn || !r.Built || !r.StartedAt.Equal(t0) {
		t.Errorf("modlog run %+v, want its start kept", r)
	}
	if _, ok := got["tags"]; ok {
		t.Errorf("tags run saved after a failed Resume: %+v", got["tags"])
	}
	if r := got["levels"]; r.Mode != core.ModeOff || r.Built {
		t.Errorf("levels run %+v", r)
	}
	if len(got) != len(features())-1 {
		t.Errorf("%d runs saved, want every feature module's but tags", len(got))
	}
	p := posts.posts[modLog]
	if len(p) != 1 || len(p[0].Embeds) != 1 {
		t.Fatalf("mod log posts %+v", posts.posts)
	}
	e := p[0].Embeds[0]
	fields := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		fields = append(fields, f.Name+": "+f.Value)
	}
	if e.Title != "Features changed" || len(fields) != 1 ||
		!strings.HasPrefix(fields[0], "antispam: On → Shadow · <@42> · <t:") {
		t.Errorf("start post %q: %q, want antispam's change alone (tags is down)", e.Title, fields)
	}

	// The next start, tags' Resume failing again: nothing to post (no repeat of antispam's
	// change, tags still down).
	runs, err = modes.Runs(t.Context(), pool, testGuild)
	if err != nil {
		t.Fatal(err)
	}
	if again := start(runs, true); len(again.posts) != 0 {
		t.Errorf("posts %+v, want none while only tags' Resume fails", again.posts)
	}

	// Then tags' Resume passes: its run is saved, and its change posted (its last run is absent).
	runs, err = modes.Runs(t.Context(), pool, testGuild)
	if err != nil {
		t.Fatal(err)
	}
	posts = start(runs, false)
	if p := posts.posts[modLog]; len(p) != 1 || len(p[0].Embeds[0].Fields) != 1 ||
		!strings.HasPrefix(p[0].Embeds[0].Fields[0].Name+": "+p[0].Embeds[0].Fields[0].Value, "tags: Off → On") {
		t.Errorf("posts %+v, want tags' change alone", posts.posts)
	}
	runs, err = modes.Runs(t.Context(), pool, testGuild)
	if err != nil {
		t.Fatal(err)
	}
	if again := start(runs, false); len(again.posts) != 0 {
		t.Errorf("posts %+v with no change", again.posts)
	}
}

// TestRunsSavedAfterStart: the process saves the runs (fullBot.started) only once the host
// started; a host that fails to start saves none.
func TestRunsSavedAfterStart(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		startErr error
		want     []string
	}{
		{"started", nil, []string{"build", "host start", "started"}},
		{"start fails", errors.New("boom"), []string{"build", "host start"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			o := &order{}
			ctx, cancel := context.WithCancel(t.Context())
			p := testProcess(o, &gatewayFake{o: o}, false, func(context.Context, binding.Binding) (fullBot, error) {
				o.add("build")
				return fullBot{
					host: hostFake{o: o, name: "host", startErr: tt.startErr}, posts: postsFake{o: o}, shadow: shadowFake{o: o},
					started: func(context.Context) { o.add("started"); cancel() },
				}, nil
			})
			_ = p.run(ctx, binding.Binding{Guild: discordtest.GuildID, Via: binding.ViaJoin}, func() {})
			if got := o.get(); len(got) < len(tt.want) || !slices.Equal(got[:len(tt.want)], tt.want) ||
				tt.startErr != nil && slices.Contains(got, "started") {
				t.Errorf("steps = %q, want them to begin %q", got, tt.want)
			}
		})
	}
}

// TestRestarter: a restart is available under the policies that start the bot again every time
// (not on-failure:<n>, whose count Docker doesn't reset while the bot runs); Restart
// ends the run once (then ErrShuttingDown, as once a signal ended it), and the run's clean end
// becomes errRestart, which main exits 75 on, after the normal shutdown drained the host.
func TestRestarter(t *testing.T) {
	t.Parallel()
	for policy, want := range map[string]bool{
		"": false, "no": false, "always": true, "unless-stopped": true, "on-failure": true, "on-failure:3": false,
	} {
		if got := newRestarter(t.Context(), func() {}, policy, func() {}).Available(); got != want {
			t.Errorf("policy %q: available %v, want %v", policy, got, want)
		}
	}

	o := &order{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := newRestarter(ctx, cancel, "unless-stopped", func() {})
	p := testProcess(o, &gatewayFake{o: o}, false, func(context.Context, binding.Binding) (fullBot, error) {
		return fullBot{
			host: hostFake{o: o, name: "host"}, posts: postsFake{o: o}, shadow: shadowFake{o: o},
			started: func(context.Context) {
				if err := r.Restart(); err != nil {
					t.Errorf("restart: %v", err)
				}
			},
		}, nil
	})
	err := r.after(p.run(ctx, binding.Binding{Guild: discordtest.GuildID, Via: binding.ViaJoin}, func() { o.add("stop") }),
		slog.New(slog.DiscardHandler))
	if !errors.Is(err, errRestart) || exitRestart != 75 {
		t.Errorf("run = %v, want errRestart (exit %d)", err, exitRestart)
	}
	if want := []string{"host start", "open", "stop", "gateway", "host", "shadowlog", "logpost", "rest", "pool"}; !slices.Equal(o.get(), want) {
		t.Errorf("steps = %q, want %q", o.get(), want)
	}
	if err := r.Restart(); !errors.Is(err, dashboard.ErrShuttingDown) {
		t.Errorf("second restart = %v, want ErrShuttingDown", err)
	}

	// A signal's stop isn't a restart; a failed run stays its failure.
	sig, stop := context.WithCancel(t.Context())
	stop()
	quiet := newRestarter(sig, stop, "always", func() {})
	if err := quiet.Restart(); !errors.Is(err, dashboard.ErrShuttingDown) {
		t.Errorf("restart after a signal = %v", err)
	}
	if err := quiet.after(nil, slog.New(slog.DiscardHandler)); err != nil {
		t.Errorf("after a signal = %v, want nil", err)
	}
	failed := errors.New("boom")
	if err := r.after(failed, slog.New(slog.DiscardHandler)); !errors.Is(err, failed) {
		t.Errorf("after a failure = %v", err)
	}
}

// TestRestartHangs: a restart whose shutdown never ends exits after 30 s; one that was refused, or a
// signal's stop, doesn't.
func TestRestartHangs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		var exits atomic.Int32
		r := newRestarter(ctx, stop, "always", func() { exits.Add(1) })
		time.Sleep(time.Hour)
		if err := r.Restart(); err != nil || ctx.Err() == nil {
			t.Fatalf("restart = %v, context %v", err, ctx.Err())
		}
		if err := r.Restart(); err == nil {
			t.Error("a second restart was taken")
		}
		time.Sleep(restartTimeout - time.Second)
		synctest.Wait()
		if exits.Load() != 0 {
			t.Error("exited before the shutdown had its time")
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if exits.Load() != 1 {
			t.Errorf("%d exits, want 1", exits.Load())
		}

		quiet := newRestarter(ctx, stop, "always", func() { exits.Add(1) })
		if err := quiet.Restart(); err == nil {
			t.Error("a restart after a stop was taken")
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if exits.Load() != 1 {
			t.Error("a refused restart exits")
		}
	})
}

// TestModesView: the dashboard's view lists each feature module with the modes it offers,
// the mode it runs in, the one stored now and its settings group, and the modules group's version
// and problems.
func TestModesView(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	load(t, pool)
	setStored(t, pool, settings.ModulesGroup, `{"antispam": "shadow", "levels": "loud", "bogus": "on"}`)
	set, _ := load(t, pool)
	set.modes = allModes(core.ModeOff) // as the bot started, before the change
	text := testText(t)
	b := newFeatureBuild(t.Context(), set, nil, discordOut{}, time.Now(), text, slog.New(slog.DiscardHandler))
	view := newModesView(b, set, text).Modules()
	mods, problems := view.Features, view.Problems
	if want := set.modulesGroup.Snapshot().Version; view.Version != want || want == 0 {
		t.Errorf("version %d, want the group's %d", view.Version, want)
	}
	byName := map[string]dashboard.ModuleMode{}
	for _, m := range mods {
		byName[m.Name] = m
	}
	if len(mods) != len(features()) {
		t.Errorf("%d modules, want %d", len(mods), len(features()))
	}
	as := byName["antispam"]
	if as.Running != core.ModeOff || as.Stored != core.ModeShadow || len(as.Modes) != 3 || as.Group != "antispam" {
		t.Errorf("antispam %+v", as)
	}
	if mod := byName["mod"]; len(mod.Modes) != 2 || mod.Group != "mod" {
		t.Errorf("mod %+v", mod)
	}
	msgs := make([]string, 0, len(problems))
	for _, p := range problems {
		msgs = append(msgs, p.Field())
	}
	if !slices.Equal(msgs, []string{"levels", "bogus"}) {
		t.Errorf("problems on %q", msgs)
	}
}

// TestSilentLabels: the inner switches (settings.FieldInfo.Silent) are
// github.hints and github.fixed, each named by its settings text in English and from the catalog in en-XA;
// a key that is no switch reads as itself.
func TestSilentLabels(t *testing.T) {
	t.Parallel()
	text, err := newFieldText(i18ntest.Catalog(t), testGuild)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"github.hints": "Issue hints: Shadow",
		"github.fixed": "Fix notices: Shadow",
	}
	if got := slices.Sorted(maps.Keys(text.silent)); !slices.Equal(got, slices.Sorted(maps.Keys(want))) {
		t.Errorf("inner switches %q, want %q", got, slices.Sorted(maps.Keys(want)))
	}
	en, pseudo := i18ntest.Catalog(t).Printer(), i18ntest.Pseudo(t)
	for key, label := range want {
		if got := en.Text(text.silentLabel(key)); got != label {
			t.Errorf("%s reads %q, want %q", key, got, label)
		}
		i18ntest.NoEnglish(t, pseudo.Text(text.silentLabel(key)))
	}
	if got := en.Text(text.silentLabel("tags.prefix")); got != "tags.prefix" {
		t.Errorf("a key that is no switch reads %q", got)
	}
}

// TestShadowFeatures: the shadow log knows every feature with a Shadow mode, under the names their
// recorders use, with its label and settings group.
func TestShadowFeatures(t *testing.T) {
	t.Parallel()
	catalog := i18ntest.Catalog(t)
	text, err := newFieldText(catalog, testGuild)
	if err != nil {
		t.Fatal(err)
	}
	infos := shadowFeatures(text)
	got := make([]string, 0, len(infos))
	for _, f := range infos {
		label := catalog.Printer().Text(f.Label)
		if label == "" || strings.Contains(label, ".") {
			t.Errorf("%s has no label: %q", f.Name, label)
		}
		got = append(got, f.Name+":"+f.Group)
	}
	want := []string{"antispam:antispam", "tags:tags", "autoresp:", "sticky:", "welcome:welcome", "levels:levels", "github:github", "extannounce:extannounce", "starboard:starboard"}
	if !slices.Equal(got, want) {
		t.Errorf("features %q, want %q", got, want)
	}
}

// offFake is a feature module whose dashboard section works while it is Off.
type offFake struct {
	webapi.Provider
	ended context.Context //nolint:containedctx // what EnterOff was given
}

func (f *offFake) EnterOff(ctx context.Context) { f.ended = ctx }

// TestOffPages: featureBuild.featureOrOffPage builds a feature's section only while the feature is Off with
// valid settings (ADR 0032 §7), on Discord access that refuses every write, a post to the mod log
// too, and calls EnterOff with the bot's context.
func TestOffPages(t *testing.T) {
	t.Parallel()
	const modLog snowflake.ID = 1215000000000000777
	bad := []core.FieldError{core.ErrText("tags.x", "bad")}
	for _, tt := range []struct {
		name     string
		mode     core.Mode
		problems []core.FieldError
		want     bool
	}{
		{"off", core.ModeOff, nil, true},
		{"off with problems", core.ModeOff, bad, false},
		{"on, not built", core.ModeOn, bad, false},
		{"shadow, not built", core.ModeShadow, bad, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			set := defaultSettings(t)
			set.shared = group[core.Shared]{src: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}})}
			r, posts := &discordtest.Rest{}, &postLog{}
			b := &featureBuild{
				ctx: t.Context(), set: set, out: discordOut{rest: r, posts: posts}, log: slog.New(slog.DiscardHandler),
				running: map[string]core.Mode{"tags": tt.mode},
			}
			f := &offFake{}
			var out discordOut
			got := b.featureOrOffPage("tags", tt.problems, func(o discordOut) offFeature { out = o; return f })
			if ok := got.page == webapi.Provider(f) && f.ended == t.Context(); ok != tt.want {
				t.Fatalf("page %v, EnterOff %v; want a section: %v", got.page, f.ended, tt.want)
			}
			if !isStandIn(got.module) || got.step != nil {
				t.Errorf("module %T, step %v; want the stand-in alone", got.module, got.step)
			}
			if !tt.want {
				if out.rest != nil {
					t.Error("built")
				}
				return
			}
			out.posts.Enqueue(t.Context(), modLog, logpost.Post{})
			if _, err := out.rest.CreateMessage(modLog, discord.MessageCreate{Content: "x"}); err == nil {
				t.Error("a message was sent")
			}
			if calls := r.Calls(); len(calls) != 0 || len(posts.posts) != 0 {
				t.Errorf("Discord calls %+v, posts %+v", calls, posts.posts)
			}
		})
	}
}

// TestOffSections: with every feature Off the dashboard has the sections of the features whose content is
// prepared while Off, and of no other but anti-spam's cases; of the features themselves the host has stand-ins only, with
// no command and no chain step. One with invalid settings has no section.
func TestOffSections(t *testing.T) {
	t.Parallel()
	// Anti-spam's is its cases, which are there in every mode.
	prepared := []string{"antispam", "autoresp", "levels", "starboard", "sticky", "tags", "updates"}
	for _, tt := range []struct {
		name    string
		invalid func(s *botSettings)
		want    []string
	}{
		{"valid", func(*botSettings) {}, prepared},
		{"tags invalid", func(s *botSettings) { s.tags.problems = []core.FieldError{core.ErrText("tags.prefix", "bad")} }, []string{"antispam", "autoresp", "levels", "starboard", "sticky", "updates"}},
		{"levels invalid", func(s *botSettings) { s.levels.problems = []core.FieldError{core.ErrText("levels.x", "bad")} }, []string{"antispam", "autoresp", "starboard", "sticky", "tags", "updates"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool, r := testdb.Pool(t), &discordtest.Rest{}
			set := registeredSettings(t, pool, core.ModeOff)
			tt.invalid(&set)
			built, err := buildHost(t.Context(), dashboardConfig(t), discordtest.GuildID, set, pool, i18ntest.Catalog(t), discordtest.Client(r),
				readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, mod := range built.host.Modules() {
				switch m := mod.(type) {
				case *dashboard.Dashboard:
					for _, route := range m.Routes() {
						rest, isSection := strings.CutPrefix(route.Path, webapi.SectionPrefix)
						name, _, _ := strings.Cut(rest, "/")
						if _, isFeature := set.modes[name]; isSection && isFeature && !slices.Contains(got, name) {
							got = append(got, name)
						}
					}
				case offFeature:
					t.Errorf("%s is registered while Off", mod.Name())
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("sections of features %q, want %q", got, tt.want)
			}
			for _, step := range built.chain {
				if _, ok := step.(offFeature); ok {
					t.Errorf("chain step %T of a feature that is Off", step)
				}
			}
			for _, g := range built.host.Gates() {
				if _, isFeature := set.modes[g.Module]; isFeature {
					t.Errorf("%s %s of %s, which is Off", g.Kind, g.Key, g.Module)
				}
			}
			if calls := r.Calls(); len(calls) != 0 {
				t.Errorf("Discord calls %+v", calls)
			}
		})
	}
}
