package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// fakeBindings is a bindingStore holding at most one binding.
type fakeBindings struct {
	b       binding.Binding
	bound   bool
	adopted []snowflake.ID
	err     error
	// race, when set, is the binding another writer stores just before Adopt's insert.
	race *binding.Binding
}

func (f *fakeBindings) Load(context.Context) (binding.Binding, bool, error) {
	return f.b, f.bound, f.err
}

func (f *fakeBindings) Adopt(_ context.Context, guild snowflake.ID) (binding.Binding, bool, error) {
	f.adopted = append(f.adopted, guild)
	if f.race != nil {
		f.b, f.bound = *f.race, true
	}
	if f.bound {
		return f.b, false, nil
	}
	f.b, f.bound = binding.Binding{Guild: guild, Via: binding.ViaAdopt}, true
	return f.b, true, nil
}

// TestAdopt goes through ADR 0012 §5's table, and the failures around it.
func TestAdopt(t *testing.T) {
	t.Parallel()
	const (
		guild = snowflake.ID(1215000000000000001)
		other = snowflake.ID(1215000000000000002)
	)
	joined := binding.Binding{Guild: guild, Via: binding.ViaJoin}
	adopted := binding.Binding{Guild: guild, Via: binding.ViaAdopt}
	tests := []struct {
		name    string
		store   fakeBindings
		env     string
		want    binding.Binding
		bound   bool
		err     string
		adopted []snowflake.ID
		logs    []string // level and message of each record
	}{
		{name: "none, unset: setup mode"},
		{
			name: "none, set: adopted", env: guild.String(), want: adopted, bound: true,
			adopted: []snowflake.ID{guild}, logs: []string{"INFO binding: adopted GUILD_ID"},
		},
		{name: "bound, unset: run", store: fakeBindings{b: joined, bound: true}, want: joined, bound: true},
		{
			name: "bound, same ID: run, warned", store: fakeBindings{b: joined, bound: true}, env: guild.String(),
			want: joined, bound: true, logs: []string{"WARN GUILD_ID: ignored, remove it"},
		},
		{
			name: "bound, other ID: refused", store: fakeBindings{b: joined, bound: true}, env: other.String(),
			err: "GUILD_ID 1215000000000000002 is not the bound server 1215000000000000001: remove GUILD_ID",
		},
		{
			name: "another writer bound the same", store: fakeBindings{race: &joined}, env: guild.String(),
			want: joined, bound: true, adopted: []snowflake.ID{guild}, logs: []string{"WARN GUILD_ID: ignored, remove it"},
		},
		{
			name: "another writer bound another", store: fakeBindings{race: &joined}, env: other.String(),
			adopted: []snowflake.ID{other},
			err:     "GUILD_ID 1215000000000000002 is not the bound server 1215000000000000001: remove GUILD_ID",
		},
		{name: "GUILD_ID not an ID", env: "abc", err: "GUILD_ID: not an ID: "},
		{name: "GUILD_ID 0", env: "0", err: "GUILD_ID: 0: not an ID"},
		{name: "database down", store: fakeBindings{err: errors.New("down")}, env: guild.String(), err: "load binding: down"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			logs := &recorder{}
			store := tt.store
			b, bound, err := adopt(t.Context(), &store, env(map[string]string{"GUILD_ID": tt.env}), slog.New(logs))
			if tt.err != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.err) || bound || b != (binding.Binding{}) {
					t.Errorf("adopt = %+v, %v, %v; want error %q", b, bound, err, tt.err)
				}
			} else if err != nil || b != tt.want || bound != tt.bound {
				t.Errorf("adopt = %+v, %v, %v; want %+v, %v", b, bound, err, tt.want, tt.bound)
			}
			if !slices.Equal(store.adopted, tt.adopted) {
				t.Errorf("Adopt calls %v, want %v", store.adopted, tt.adopted)
			}
			got := make([]string, 0, len(logs.recs))
			for _, r := range logs.recs {
				got = append(got, r.level.String()+" "+r.msg)
			}
			if !slices.Equal(got, tt.logs) {
				t.Errorf("logs %q, want %q", got, tt.logs)
			}
		})
	}
}

// TestAdoptStore adopts GUILD_ID into a real store; the next start reads it back, warned, and
// an empty database without GUILD_ID is unbound (setup mode).
func TestAdoptStore(t *testing.T) {
	t.Parallel()
	store := binding.NewStore(testdb.Pool(t))
	get := env(map[string]string{"GUILD_ID": testGuild.String()})
	logs := &recorder{}
	for range 2 {
		b, bound, err := adopt(t.Context(), store, get, slog.New(logs))
		if want := (binding.Binding{Guild: testGuild, Via: binding.ViaAdopt}); err != nil || !bound || b != want {
			t.Fatalf("adopt = %+v, %v, %v; want %+v", b, bound, err, want)
		}
	}
	got := make([]string, 0, len(logs.recs))
	for _, r := range logs.recs {
		got = append(got, r.msg+" "+r.attrs["guild_id"])
	}
	want := []string{"binding: adopted GUILD_ID 349436576037732353", "GUILD_ID: ignored, remove it 349436576037732353"}
	if !slices.Equal(got, want) {
		t.Errorf("logs %q, want %q", got, want)
	}
	if b, bound, err := adopt(t.Context(), binding.NewStore(testdb.Pool(t)), env(nil), slog.New(slog.DiscardHandler)); err != nil || bound {
		t.Errorf("unbound = %+v, %v, %v; want not bound", b, bound, err)
	}
}

// TestBindingLogView: the dashboard's binding log is binding.Store.Log for the server asked,
// each row's id, time, action and server carried over, paged by id.
func TestBindingLogView(t *testing.T) {
	t.Parallel()
	store := binding.NewStore(testdb.Pool(t))
	ctx := t.Context()
	for _, step := range []func() error{
		func() error { _, _, err := store.Bind(ctx, 5); return err },
		func() error { _, _, err := store.Unbind(ctx, 5); return err },
		func() error { _, _, err := store.Adopt(ctx, 6); return err },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	v := bindingLogView{store}
	rows, err := v.BindingLog(ctx, 5, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Action != dashboard.BindingUnbound || rows[1].Action != dashboard.BindingBound ||
		rows[0].GuildID != 5 || rows[1].GuildID != 5 || rows[1].ID >= rows[0].ID || rows[0].At.IsZero() {
		t.Fatalf("server 5: %+v", rows)
	}
	if page, err := v.BindingLog(ctx, 5, rows[0].ID, 10); err != nil || len(page) != 1 || page[0].ID != rows[1].ID || !page[0].At.Equal(rows[1].At) {
		t.Errorf("below %d: %+v, %v, want %+v", rows[0].ID, page, err, rows[1])
	}
	if other, err := v.BindingLog(ctx, 6, 0, 10); err != nil || len(other) != 1 ||
		other[0].Action != dashboard.BindingAdopted || other[0].GuildID != 6 {
		t.Errorf("server 6: %+v, %v", other, err)
	}
}
