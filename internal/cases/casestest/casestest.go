// Package casestest moves cases in time for tests of features that count them
// (cases.Service.CountRecent), on the database's clock. Test-only: its SQL is plain, as a test's
// may be (docs/code-standard.md#sql), and cases owns the table it updates.
package casestest

import (
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
)

// Age sets case caseID's opening time to now() - opened and, when expires is set, its expiry to
// now() + *expires (negative for a case that has expired); a nil expires leaves the expiry as it
// is. Now is the database's now(), the start of q's transaction, so within one transaction it is the
// instant CountRecent compares with.
func Age(tb testing.TB, q db.DBTX, caseID int64, opened time.Duration, expires *time.Duration) {
	tb.Helper()
	var exp *int64
	if expires != nil {
		us := expires.Microseconds()
		exp = &us
	}
	tag, err := q.Exec(tb.Context(), `UPDATE cases
SET created_at = now() - $2::bigint * interval '1 microsecond',
    expires_at = CASE WHEN $3::bigint IS NULL THEN expires_at ELSE now() + $3::bigint * interval '1 microsecond' END
WHERE id = $1`, caseID, opened.Microseconds(), exp)
	if err != nil {
		tb.Fatalf("age case id %d: %v", caseID, err)
	}
	if tag.RowsAffected() != 1 {
		tb.Fatalf("age case id %d: no such case", caseID)
	}
}
