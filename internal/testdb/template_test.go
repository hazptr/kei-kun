package testdb

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestTemplates: processes that need a template at once build it once, and building one drops those
// no process uses, half built ones included, and no other.
func TestTemplates(t *testing.T) {
	t.Parallel()
	Pool(t) // so this process holds the suite's template
	base := serverURL(t)
	srv, err := shared()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), templateTimeout)
	defer cancel()
	id := templatePrefix + "0" + strings.ToLower(rand.Text())
	old, half, wanted := id+"_old", id+"_half_building", id+"_new"
	exists := func(name string) bool {
		t.Helper()
		var have bool
		if err := srv.admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&have); err != nil {
			t.Fatal(err)
		}
		return have
	}
	for _, name := range []string{old, half} {
		if _, err := srv.admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
			t.Fatal(err)
		}
	}
	sessions := make([]*pgx.Conn, 4)
	var wg sync.WaitGroup
	for i := range sessions {
		wg.Go(func() {
			conn, err := useTemplate(ctx, base, wanted)
			if err != nil {
				t.Error(err)
				return
			}
			sessions[i] = conn
		})
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	if exists(old) || exists(half) || !exists(wanted) || !exists(srv.template) {
		t.Errorf("unused %t, half built %t, new %t, the suite's %t; want the last two only",
			exists(old), exists(half), exists(wanted), exists(srv.template))
	}
	// One session is enough to keep it.
	for _, conn := range sessions[1:] {
		if err := conn.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	drop := func() {
		t.Helper()
		if _, err := sessions[0].Exec(ctx, `SELECT pg_advisory_lock(`+buildLock+`)`); err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		if err := dropUnused(ctx, conn, srv.template); err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	drop()
	if !exists(wanted) {
		t.Error("a template in use was dropped")
	}
	if _, err := sessions[0].Exec(ctx, `SELECT pg_advisory_unlock_shared(`+nameLock+`)`, wanted); err != nil {
		t.Fatal(err)
	}
	drop()
	if exists(wanted) {
		t.Error("an unused template is still there")
	}
	if err := sessions[0].Close(ctx); err != nil {
		t.Fatal(err)
	}
}
