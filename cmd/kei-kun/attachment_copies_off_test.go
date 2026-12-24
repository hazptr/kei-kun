package main

import (
	"os"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestAttachmentCopiesOff: migration 00065 switches off copies stored as on while nothing copied, as a
// version of its own, and touches no one else.
func TestAttachmentCopiesOff(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../internal/db/migrations/00065_attachment_copies_off.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(src), "-- +goose Down")
	pool := testdb.Pool(t)
	const on, off, unset = snowflake.ID(1), snowflake.ID(2), snowflake.ID(3)
	put(t, pool, on, map[string]string{
		"modlog": `{"attachment_copies": true, "attachment_budget": 50}`,
		"tags":   `{"attachment_copies": true}`,
	})
	put(t, pool, off, map[string]string{"modlog": `{"attachment_copies": false}`})
	put(t, pool, unset, map[string]string{"modlog": `{"attachment_budget": 50}`})
	for range 2 { // a second run finds nothing to do
		runSQL(t, pool, up)
	}
	docs, rows := storedDocs(t, pool, on), auditRows(t, pool, on)
	wantDoc(t, "on", docs, "modlog", `{"attachment_copies": false, "attachment_budget": 50}`)
	wantDoc(t, "another group", docs, "tags", `{"attachment_copies": true}`)
	if len(rows) != 3 || !strings.HasPrefix(rows["modlog 2"], "upgrade 0 ") {
		t.Errorf("history %v", rows)
	}
	wantDoc(t, "off", storedDocs(t, pool, off), "modlog", `{"attachment_copies": false}`)
	wantDoc(t, "unset", storedDocs(t, pool, unset), "modlog", `{"attachment_budget": 50}`)
	if n := len(auditRows(t, pool, off)) + len(auditRows(t, pool, unset)); n != 2 {
		t.Errorf("%d history rows of the others, want the 2 they had", n)
	}
}
