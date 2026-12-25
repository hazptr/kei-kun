package main

import (
	"context"
	"testing"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// fakeBindings is a process's binding store holding at most one binding.
type fakeBindings struct {
	b     binding.Binding
	bound bool
	err   error
}

func (f *fakeBindings) Load(context.Context) (binding.Binding, bool, error) {
	return f.b, f.bound, f.err
}

// TestBindingLogView: the dashboard's binding log is binding.Store.Log for the server asked,
// each row's id, time, action and server carried over, paged by id.
func TestBindingLogView(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	store := binding.NewStore(pool)
	ctx := t.Context()
	for _, step := range []func() error{
		func() error { _, _, err := store.Bind(ctx, 5); return err },
		func() error { _, _, err := store.Unbind(ctx, 5); return err },
		func() error {
			_, err := pool.Exec(ctx, `INSERT INTO binding_log (action, guild_id) VALUES ('adopted', 6)`)
			return err
		},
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
