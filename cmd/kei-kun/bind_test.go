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
// an empty database without GUILD_ID doesn't start.
func TestAdoptStore(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	get := env(map[string]string{"GUILD_ID": testGuild.String()})
	logs := &recorder{}
	for range 2 {
		b, err := boundServer(t.Context(), pool, get, slog.New(logs))
		if want := (binding.Binding{Guild: testGuild, Via: binding.ViaAdopt}); err != nil || b != want {
			t.Fatalf("boundServer = %+v, %v; want %+v", b, err, want)
		}
	}
	got := make([]string, 0, len(logs.recs))
	for _, r := range logs.recs {
		got = append(got, r.msg+" "+r.attrs["guild_id"])
	}
	want := []string{
		"binding: adopted GUILD_ID 349436576037732353", "binding: server 349436576037732353",
		"GUILD_ID: ignored, remove it 349436576037732353", "binding: server 349436576037732353",
	}
	if !slices.Equal(got, want) {
		t.Errorf("logs %q, want %q", got, want)
	}
	if _, err := boundServer(t.Context(), testdb.Pool(t), env(nil), slog.New(slog.DiscardHandler)); !errors.Is(err, errNotBound) ||
		err.Error() != "not bound: set GUILD_ID" {
		t.Errorf("unbound = %v", err)
	}
}
