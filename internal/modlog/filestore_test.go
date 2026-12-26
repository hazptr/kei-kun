package modlog

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// unmatched counts the stored rows without a file and the files without a stored row.
func unmatched(tb testing.TB, q db.DBTX) (missing, spare int) {
	tb.Helper()
	if err := q.QueryRow(tb.Context(), `SELECT
		(SELECT count(*) FROM attachment_copies a WHERE state = 'stored' AND NOT EXISTS (SELECT 1 FROM attachment_files f WHERE f.sha256 = a.sha256)),
		(SELECT count(*) FROM attachment_files f WHERE NOT EXISTS (SELECT 1 FROM attachment_copies a WHERE state = 'stored' AND f.sha256 = a.sha256))`,
	).Scan(&missing, &spare); err != nil {
		tb.Fatal(err)
	}
	return missing, spare
}

// TestStoreDropConcurrent: the same few files stored, purged, removed and deleted with their member at
// once: at no time has a stored row no file, and after a purge no file is without a row.
func TestStoreDropConcurrent(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	const rounds, author = 60, snowflake.ID(77)
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range rounds {
				m := CopyMeta{AttachmentID: snowflake.ID(1000*w + i + 1), GuildID: 1, MessageID: 1, AuthorID: author, Filename: "a.png"}
				if err := store(t.Context(), pool, m, pngBytes(byte(i%3))); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Go(func() {
		for i := range rounds {
			sum := hashOf(pngBytes(byte(i % 3)))
			if err := deleteStoredCopies(t.Context(), pool, [][]byte{sum[:]}); err != nil {
				t.Error(err)
			}
			if err := dropFiles(t.Context(), pool); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Go(func() {
		for range rounds {
			if err := db.InTx(t.Context(), pool, func(tx pgx.Tx) error { return DeleteMember(t.Context(), tx, author, false) }); err != nil {
				t.Error(err)
			}
			if missing, _ := unmatched(t, pool); missing != 0 {
				t.Errorf("%d stored rows without a file", missing)
			}
		}
	})
	wg.Wait()
	if err := dropFiles(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	if missing, spare := unmatched(t, pool); missing != 0 || spare != 0 {
		t.Errorf("%d stored rows without a file, %d files without a row", missing, spare)
	}
}

// TestStoreRemoved: a file someone removed while it was on its way isn't stored.
func TestStoreRemoved(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	body := pngBytes(1)
	if n, err := removeFile(t.Context(), pool, hashOf(body), guildID, moderatorID); err != nil || n != 0 {
		t.Fatalf("removed %d, %v", n, err)
	}
	m := CopyMeta{AttachmentID: 1, GuildID: guildID, MessageID: 1, AuthorID: authorID, Filename: "a\x00\xff.png"}
	if err := store(t.Context(), pool, m, body); err != nil {
		t.Fatal(err)
	}
	var state, name string
	if err := pool.QueryRow(t.Context(), `SELECT state, filename FROM attachment_copies`).Scan(&state, &name); err != nil || state != "removed" || name != "a�.png" {
		t.Errorf("row %q, %q, %v", state, name, err)
	}
	if files, _, err := filesSize(t.Context(), pool); err != nil || files != 0 {
		t.Errorf("%d files, %v", files, err)
	}
}

// TestStoreSecondRow: an attachment copied twice keeps its first row, and stores no file for the second.
func TestStoreSecondRow(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	m := CopyMeta{AttachmentID: 1, GuildID: guildID, MessageID: 1, AuthorID: authorID}
	if err := insertCopy(t.Context(), pool, m, CopyFailed, -1); err != nil {
		t.Fatal(err)
	}
	if err := store(t.Context(), pool, m, pngBytes(1)); err != nil {
		t.Fatal(err)
	}
	if missing, spare := unmatched(t, pool); missing != 0 || spare != 0 {
		t.Errorf("%d rows without a file, %d files without a row", missing, spare)
	}
}

// TestServeParts: a file of several parts is served whole and by range, reading no part it doesn't need.
func TestServeParts(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	body := bytes.Repeat([]byte("0123456789abcdefg"), (2*filePart+500)/17)
	copy(body, pngBytes(1))
	a := h.file(1, body)
	h.create(withFiles(message(1, chanA, "x"), a))
	h.drain(t)
	h.deleteMessage(chanA, 1)
	h.wantFile(t, "whole", 1, body)
	for from, want := range map[string]string{
		"bytes=1048570-1048585": string(body[1048570:1048586]),
		"bytes=-3":              string(body[len(body)-3:]),
	} {
		w := h.request(t, http.MethodGet, "/files/1", "Range", from)
		if w.Code != http.StatusPartialContent || w.Body.String() != want {
			t.Errorf("%s: %d, %d bytes", from, w.Code, w.Body.Len())
		}
	}
	if w := h.request(t, http.MethodGet, "/files/1", "Range", "bytes=99999999-"); w.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("past the end: %d", w.Code)
	}
}

// TestFileReader: any order of reads and seeks sees the file; one deleted on the way is an error, not a
// short file.
func TestFileReader(t *testing.T) {
	t.Parallel()
	body := []byte(strings.Repeat("abcdefg", 100))
	gone := false
	f := func() *fileReader {
		return &fileReader{size: int64(len(body)), part: func(first, n int) ([]byte, error) {
			if gone {
				return nil, nil
			}
			return body[first:min(first+min(n, 64), len(body))], nil
		}}
	}
	if err := iotest.TestReader(f(), body); err != nil {
		t.Error(err)
	}
	gone = true
	r := f()
	if _, err := io.ReadAll(r); !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(r.err, io.ErrUnexpectedEOF) {
		t.Errorf("deleted: %v, kept %v", err, r.err)
	}
}

// TestStoreHoldsNoMessage: a file being stored keeps no event of its message waiting: neither takes a lock the
// other's statements wait for.
func TestStoreHoldsNoMessage(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	tx, err := h.m.copies.cfg.DB.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err := lockFiles(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if err := storeFile(t.Context(), tx, CopyMeta{AttachmentID: 1, MessageID: messageID(1), AuthorID: authorID}, hashOf(png(1)), "image/png", png(1)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	h.create(message(1, chanA, "x"))
	h.edit(message(1, chanA, ""), "y")
	h.deleteMessage(chanA, 1)
	if took := time.Since(start); took > db.HandlerTimeout {
		t.Errorf("three events took %s", took)
	}
	if n := len(h.logs.Errors()); n != 0 {
		t.Errorf("%d errors logged", n)
	}
}

// TestDeleteMemberHoldsNoMessage: while a member's files are being deleted, which takes seconds for many, a bulk
// delete that names a message of theirs goes through, others' messages in it included; so does Remove file after.
func TestDeleteMemberHoldsNoMessage(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.create(withFiles(message(1, chanA, "theirs"), h.file(1, png(1))))
	other := message(2, chanA, "another's")
	other.Author.ID = authorID + 1
	h.create(other)
	h.drain(t)

	// Another transaction's lock on the file stands for the seconds its deletion takes.
	tx, err := h.m.copies.cfg.DB.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	var pid int
	if err := tx.QueryRow(t.Context(), `SELECT pg_backend_pid() FROM attachment_files FOR UPDATE`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	waiting := func(n int) {
		t.Helper()
		for got := -1; got < n; time.Sleep(5 * time.Millisecond) {
			if err := h.db.QueryRow(t.Context(), `WITH RECURSIVE w AS (
				SELECT $1::int AS pid UNION SELECT a.pid FROM pg_stat_activity a JOIN w ON w.pid = ANY(pg_blocking_pids(a.pid))
			) SELECT count(*) - 1 FROM w`, pid).Scan(&got); err != nil {
				t.Fatal(err)
			}
		}
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		if err := pgx.BeginFunc(t.Context(), h.m.copies.cfg.DB, func(tx pgx.Tx) error { return DeleteMember(t.Context(), tx, authorID, false) }); err != nil {
			t.Error(err)
		}
	})
	waiting(1)
	wg.Go(func() {
		if _, err := removeFile(t.Context(), h.m.copies.cfg.DB, hashOf(png(1)), guildID, moderatorID); err != nil {
			t.Error(err)
		}
	})
	waiting(2)

	h.svc.OnEvent(discordtest.BulkDelete(h.client, guildID, chanA, messageID(1), messageID(2)))
	var logged int
	if err := h.db.QueryRow(t.Context(), `SELECT count(*) FROM message_log WHERE kind = 'deleted'`).Scan(&logged); err != nil || logged != 2 {
		t.Errorf("%d deletes logged, %v, want 2", logged, err)
	}
	if n := len(h.logs.Errors()); n != 0 {
		t.Errorf("%d errors logged", n)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
}
