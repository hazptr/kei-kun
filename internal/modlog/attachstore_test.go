package modlog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The names the start sweep will walk (ADR 0013 §16).
func isFinalName(p string) bool {
	return regexp.MustCompile(`^[0-9a-f]{2}/[0-9a-f]{64}$`).MatchString(p)
}

func isTempName(p string) bool {
	return regexp.MustCompile(`^[0-9a-f]{2}/\.tmp-[0-9a-f]{16}$`).MatchString(p)
}

// pngBytes starts like a PNG, so it sniffs as image/png; n varies the content.
func pngBytes(n byte) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{n}, 600)...)
}

// listFiles is every file and directory under dir, as slash paths, sorted.
func listFiles(tb testing.TB, dir string) []string {
	tb.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != dir {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// storedFiles are the store's final names and temp files under dir.
func storedFiles(tb testing.TB, dir string) (finals, temps []string) {
	tb.Helper()
	for _, p := range listFiles(tb, dir) {
		switch {
		case isFinalName(p):
			finals = append(finals, p)
		case isTempName(p):
			temps = append(temps, p)
		}
	}
	return finals, temps
}

func openStore(tb testing.TB, dir string, q db.DBTX) *AttachmentStore {
	tb.Helper()
	s, err := OpenAttachmentStore(dir, q)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = s.Close() })
	return s
}

func skipAsRoot(tb testing.TB) {
	tb.Helper()
	if os.Geteuid() == 0 {
		tb.Skip("root ignores file permissions")
	}
}

func TestOpenAttachmentStoreRefuses(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		setup func(tb testing.TB) string
		want  error
	}{
		{"unset", func(testing.TB) string { return "" }, ErrAttachDirUnset},
		{"missing", func(tb testing.TB) string { tb.Helper(); return filepath.Join(tb.TempDir(), "nope") }, ErrAttachDirMissing},
		{"not a directory", func(testing.TB) string { return file }, ErrAttachDirNotDir},
		{"foreign files", func(tb testing.TB) string {
			tb.Helper()
			d := tb.TempDir()
			mustWrite(tb, filepath.Join(d, "holiday.jpg"), "someone else's")
			mustMkdir(tb, filepath.Join(d, "ab"))
			return d
		}, ErrAttachDirForeign},
		{"a hidden file", func(tb testing.TB) string {
			tb.Helper()
			d := tb.TempDir()
			mustWrite(tb, filepath.Join(d, ".keep"), "")
			return d
		}, ErrAttachDirForeign},
		{"lost+found as a file", func(tb testing.TB) string {
			tb.Helper()
			d := tb.TempDir()
			mustWrite(tb, filepath.Join(d, lostFound), "")
			return d
		}, ErrAttachDirForeign},
		{"marker not a file", func(tb testing.TB) string {
			tb.Helper()
			d := tb.TempDir()
			mustMkdir(tb, filepath.Join(d, markerName))
			return d
		}, ErrAttachDirForeign},
		{"marker a symlink", func(tb testing.TB) string {
			tb.Helper()
			d := tb.TempDir()
			target := filepath.Join(tb.TempDir(), "elsewhere")
			mustWrite(tb, target, "")
			if err := os.Symlink(target, filepath.Join(d, markerName)); err != nil {
				tb.Fatal(err)
			}
			return d
		}, ErrAttachDirForeign},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := tt.setup(t)
			var before []string
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				before = listFiles(t, dir)
			}
			s, err := OpenAttachmentStore(dir, nil)
			if !errors.Is(err, tt.want) || s != nil {
				t.Fatalf("OpenAttachmentStore = %v, %v; want %v", s, err, tt.want)
			}
			if err.Error() != tt.want.Error() {
				t.Errorf("error text %q, want %q", err, tt.want)
			}
			if before != nil {
				if after := listFiles(t, dir); !slices.Equal(before, after) {
					t.Errorf("directory changed: %v, then %v", before, after)
				}
			}
		})
	}
}

func TestOpenAttachmentStoreNotWritable(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)
	for _, marked := range []bool{false, true} {
		dir := t.TempDir()
		if marked {
			mustWrite(t, filepath.Join(dir, markerName), markerText)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if _, err := OpenAttachmentStore(dir, nil); !errors.Is(err, ErrAttachDirNotWritable) {
			t.Errorf("marked %v: error = %v, want ErrAttachDirNotWritable", marked, err)
		}
	}
}

func TestOpenAttachmentStoreClaims(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"empty", "fresh filesystem"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if name == "fresh filesystem" {
				mustMkdir(t, filepath.Join(dir, lostFound))
			}
			s := openStore(t, dir, nil)
			b, err := os.ReadFile(filepath.Join(dir, markerName))
			if err != nil || string(b) != markerText {
				t.Errorf("marker %q, %v", b, err)
			}
			if _, temps := storedFiles(t, dir); len(temps) != 0 {
				t.Errorf("probe left %v", temps)
			}
			if f, n := s.Totals(); f != 0 || n != 0 {
				t.Errorf("totals %d, %d", f, n)
			}
			// Marked and holding files: opens again, nothing touched.
			mustWrite(t, filepath.Join(dir, "unrelated"), "x")
			before := listFiles(t, dir)
			openStore(t, dir, nil)
			if after := listFiles(t, dir); !slices.Equal(before, after) {
				t.Errorf("reopen changed the directory: %v, then %v", before, after)
			}
		})
	}
}

func TestFinalName(t *testing.T) {
	t.Parallel()
	sum := fileHash(sha256.Sum256([]byte("kei")))
	x := hex.EncodeToString(sum[:])
	if got, want := sum.finalName(), x[:2]+"/"+x; got != want || !isFinalName(got) {
		t.Errorf("finalName = %q, want %q", got, want)
	}
}

func TestTempFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openStore(t, dir, nil)
	tf, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if !isTempName(tf.name) {
		t.Errorf("temp name %q", tf.name)
	}
	fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(tf.name)))
	if err != nil || fi.Mode().Perm() != filePerm {
		t.Errorf("temp file %v, %v", fi, err)
	}
	if _, err = tf.Write([]byte("first try")); err != nil {
		t.Fatal(err)
	}
	if err = tf.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err = tf.Write([]byte("second")); err != nil {
		t.Fatal(err)
	}
	if tf.Size() != 6 || string(tf.head) != "second" {
		t.Errorf("size %d, head %q", tf.Size(), tf.head)
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(tf.name)))
	if err != nil || string(b) != "second" {
		t.Errorf("file %q, %v", b, err)
	}
	var sum fileHash
	tf.h.Sum(sum[:0])
	if sum != sha256.Sum256([]byte("second")) {
		t.Error("hash covers the reset bytes")
	}
	if err := tf.Discard(); err != nil {
		t.Fatal(err)
	}
	if _, temps := storedFiles(t, dir); len(temps) != 0 {
		t.Errorf("discard left %v", temps)
	}
}

// TestStoreConfinedToDirectory plants symlinks out of the directory where the store would write:
// every subdirectory a temp file or a final name could use. Nothing is written outside.
func TestStoreConfinedToDirectory(t *testing.T) {
	t.Parallel()
	dir, outside := t.TempDir(), t.TempDir()
	s := openStore(t, dir, nil)
	for i := range 256 {
		sub := filepath.Join(dir, hex.EncodeToString([]byte{byte(i)}))
		_ = os.RemoveAll(sub) // the probe's subdirectory
		if err := os.Symlink(outside, sub); err != nil {
			t.Fatal(err)
		}
	}
	if tf, err := s.Create(); err == nil {
		_ = tf.Discard()
		t.Error("Create wrote through a symlink")
	}
	// Linking onto a final name through a planted subdirectory symlink is refused too.
	sum := fileHash(sha256.Sum256([]byte("x")))
	if err := os.Remove(filepath.Join(dir, sum.finalName()[:2])); err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, filepath.Join(dir, "00x"))
	mustWrite(t, filepath.Join(dir, "00x", "tmp"), "x")
	if err := os.Symlink(outside, filepath.Join(dir, sum.finalName()[:2])); err != nil {
		t.Fatal(err)
	}
	if linked, err := s.link("00x/tmp", sum); err == nil || linked {
		t.Errorf("link through a symlink: linked %v, err %v", linked, err)
	}
	if got := listFiles(t, outside); len(got) != 0 {
		t.Errorf("written outside the directory: %v", got)
	}
}

// TestLinkRefusesNonFile puts a directory where a final name goes: not taken for a stored file.
func TestLinkRefusesNonFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openStore(t, dir, nil)
	sum := fileHash(sha256.Sum256([]byte("y")))
	mustMkdir(t, filepath.Join(dir, filepath.FromSlash(sum.finalName())))
	tf, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	_ = tf.f.Close()
	if linked, err := s.link(tf.name, sum); err == nil || linked {
		t.Errorf("linked %v, err %v; want refused", linked, err)
	}
}

func mustWrite(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		tb.Fatal(err)
	}
}

func mustMkdir(tb testing.TB, path string) {
	tb.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		tb.Fatal(err)
	}
}

// commitBytes writes b through a temp file and commits it as attachment id.
func commitBytes(tb testing.TB, s *AttachmentStore, id uint64, b []byte) (CopyState, error) {
	tb.Helper()
	tf, err := s.Create()
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := tf.Write(b); err != nil {
		tb.Fatal(err)
	}
	return tf.Commit(tb.Context(), meta(id))
}

func meta(id uint64) CopyMeta {
	return CopyMeta{AttachmentID: snowflake.ID(id), GuildID: 1, MessageID: snowflake.ID(id + 1000), AuthorID: 7, Filename: "a.png"}
}

type copyRowRead struct {
	state       string
	sha         []byte
	size        *int64
	contentType *string
	filename    string
}

func readCopy(tb testing.TB, q db.DBTX, id uint64) (copyRowRead, bool) {
	tb.Helper()
	var r copyRowRead
	err := q.QueryRow(tb.Context(), `SELECT state, sha256, size, content_type, filename FROM attachment_copies WHERE attachment_id = $1`,
		int64(id)).Scan(&r.state, &r.sha, &r.size, &r.contentType, &r.filename)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false
	}
	if err != nil {
		tb.Fatal(err)
	}
	return r, true
}

func TestStoreCommit(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	dir := t.TempDir()
	s := openStore(t, dir, pool)
	body := pngBytes(1)
	sum := fileHash(sha256.Sum256(body))

	state, err := commitBytes(t, s, 1, body)
	if err != nil || state != CopyStored {
		t.Fatalf("commit = %q, %v", state, err)
	}
	r, ok := readCopy(t, pool, 1)
	if !ok || r.state != "stored" || !bytes.Equal(r.sha, sum[:]) || r.size == nil || *r.size != int64(len(body)) ||
		r.contentType == nil || *r.contentType != "image/png" {
		t.Errorf("row %+v", r)
	}
	got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(sum.finalName())))
	if err != nil || !bytes.Equal(got, body) {
		t.Errorf("file: %d bytes, %v", len(got), err)
	}
	if fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(sum.finalName()))); err != nil || fi.Mode().Perm() != filePerm {
		t.Errorf("file mode %v, %v", fi, err)
	}

	// The same bytes as another attachment: a second row, one file, totals unchanged.
	if state, err := commitBytes(t, s, 2, body); err != nil || state != CopyStored {
		t.Fatalf("dedupe commit = %q, %v", state, err)
	}
	// Different bytes: a second file.
	other := pngBytes(2)
	if _, err := commitBytes(t, s, 3, other); err != nil {
		t.Fatal(err)
	}
	finals, temps := storedFiles(t, dir)
	if len(finals) != 2 || len(temps) != 0 {
		t.Errorf("files %v, temps %v", finals, temps)
	}
	if f, n := s.Totals(); f != 2 || n != int64(len(body)+len(other)) {
		t.Errorf("totals %d files, %d bytes", f, n)
	}

	// A second commit for attachment 1 changes nothing; its new file is taken away again.
	if _, err := commitBytes(t, s, 1, pngBytes(3)); !errors.Is(err, ErrCopyExists) {
		t.Errorf("repeat commit error = %v, want ErrCopyExists", err)
	}
	if finals, temps := storedFiles(t, dir); len(finals) != 2 || len(temps) != 0 {
		t.Errorf("after the repeat: files %v, temps %v", finals, temps)
	}
	if f, _ := s.Totals(); f != 2 {
		t.Errorf("totals %d files after the repeat", f)
	}
}

func TestStoreCommitRemovedHash(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	dir := t.TempDir()
	s := openStore(t, dir, pool)
	body := pngBytes(9)
	sum := sha256.Sum256(body)
	if _, err := pool.Exec(t.Context(), `INSERT INTO attachment_removed (sha256, guild_id, removed_by) VALUES ($1, 1, 2)`, sum[:]); err != nil {
		t.Fatal(err)
	}
	state, err := commitBytes(t, s, 5, body)
	if err != nil || state != CopyRemoved {
		t.Fatalf("commit = %q, %v; want removed", state, err)
	}
	r, ok := readCopy(t, pool, 5)
	if !ok || r.state != "removed" || !bytes.Equal(r.sha, sum[:]) {
		t.Errorf("row %+v", r)
	}
	if finals, temps := storedFiles(t, dir); len(finals) != 0 || len(temps) != 0 {
		t.Errorf("files %v, temps %v", finals, temps)
	}
	if f, n := s.Totals(); f != 0 || n != 0 {
		t.Errorf("totals %d, %d", f, n)
	}
}

func TestStoreRecord(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := openStore(t, t.TempDir(), pool)
	ctx := t.Context()
	m := meta(10)
	m.Filename = "bad\x00name\xff.png"
	if err := s.Record(ctx, m, CopyTooLarge, 30<<20); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(ctx, meta(11), CopyGone, -1); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(ctx, meta(10), CopyFailed, -1); !errors.Is(err, ErrCopyExists) {
		t.Errorf("second record error = %v, want ErrCopyExists", err)
	}
	for _, st := range []CopyState{CopyStored, CopyRemoved, "other"} {
		if err := s.Record(ctx, meta(12), st, 1); err == nil {
			t.Errorf("Record(%q) accepted", st)
		}
	}
	r, _ := readCopy(t, pool, 10)
	if r.state != "too_large" || r.sha != nil || r.size == nil || *r.size != 30<<20 || r.filename != "badname�.png" {
		t.Errorf("too_large row %+v", r)
	}
	if r, _ := readCopy(t, pool, 11); r.state != "gone" || r.size != nil || r.contentType != nil {
		t.Errorf("gone row %+v", r)
	}
}

// failingInsert fails attachment_copies inserts while fail is set, passing the rest through.
type failingInsert struct {
	db.DBTX
	fail *atomic.Bool
}

func (f failingInsert) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.fail.Load() && strings.Contains(sql, "INSERT INTO attachment_copies") {
		return pgconn.CommandTag{}, errors.New("insert failed")
	}
	return f.DBTX.Exec(ctx, sql, args...)
}

// TestStoreCommitInsertFails keeps the file when the insert's outcome isn't known (it may have
// committed), counted as on disk, rather than a stored row without its file. A later dedupe and
// evict of the same bytes brings the totals back to zero.
func TestStoreCommitInsertFails(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	dir := t.TempDir()
	var fail atomic.Bool
	fail.Store(true)
	s := openStore(t, dir, failingInsert{pool, &fail})
	body := pngBytes(4)
	if _, err := commitBytes(t, s, 1, body); err == nil || errors.Is(err, ErrCopyExists) {
		t.Fatalf("commit error = %v, want the insert's", err)
	}
	if finals, temps := storedFiles(t, dir); len(finals) != 1 || len(temps) != 0 {
		t.Errorf("files %v, temps %v", finals, temps)
	}
	if f, n := s.Totals(); f != 1 || n != int64(len(body)) {
		t.Errorf("totals %d, %d; want the file on disk", f, n)
	}
	fail.Store(false)
	if state, err := commitBytes(t, s, 2, body); err != nil || state != CopyStored {
		t.Fatalf("dedupe commit = %q, %v", state, err)
	}
	if n, err := s.evict(t.Context(), sha256.Sum256(body)); err != nil || n != 1 {
		t.Fatalf("evict = %d, %v", n, err)
	}
	if f, n := s.Totals(); f != 0 || n != 0 {
		t.Errorf("totals %d, %d after the evict; want 0", f, n)
	}
}

// blockingDB stands for a database that doesn't answer: every statement waits for its context.
type blockingDB struct{ db.DBTX }

type ctxRow struct{ ctx context.Context } //nolint:containedctx // a test row that reports its statement's context

func (r ctxRow) Scan(...any) error { return r.ctx.Err() }

func (blockingDB) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	<-ctx.Done()
	return ctxRow{ctx}
}

func (blockingDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	<-ctx.Done()
	return pgconn.CommandTag{}, ctx.Err()
}

// TestStoreLockedDeadline: the statements under a hash's lock end at the store's own deadline,
// however long the caller's context, and release the lock.
func TestStoreLockedDeadline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openStore(t, dir, blockingDB{})
	s.lockTimeout = 20 * time.Millisecond
	if _, err := commitBytes(t, s, 1, pngBytes(8)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("commit error = %v, want the deadline", err)
	}
	if _, err := s.evict(t.Context(), sha256.Sum256(pngBytes(8))); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("evict error = %v, want the deadline", err)
	}
	if _, temps := storedFiles(t, dir); len(temps) != 0 {
		t.Errorf("temps %v", temps)
	}
	if fresh := openStore(t, t.TempDir(), nil); fresh.lockTimeout != 5*time.Second {
		t.Errorf("lock timeout %v, want 5s", fresh.lockTimeout)
	}
}

// fastDB answers at once, failing like pgx on a context already ended: no hash removed, every
// insert one row, every delete none.
type fastDB struct{ db.DBTX }

type boolRow struct {
	v   bool
	err error
}

func (r boolRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	b, ok := dest[0].(*bool)
	if !ok {
		return errors.New("fastDB: the one query it answers scans a bool")
	}
	*b = r.v
	return nil
}

func (fastDB) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	return boolRow{err: ctx.Err()}
}

func (fastDB) Exec(ctx context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	if err := ctx.Err(); err != nil {
		return pgconn.CommandTag{}, err
	}
	if strings.Contains(sql, "INSERT INTO attachment_copies") {
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	return pgconn.NewCommandTag("DELETE 0"), nil
}

// TestStoreDeadlineFromLock waits on a held hash lock for several times the store's deadline:
// the commit and the evict still succeed, since the deadline bounds the database time under the
// lock, not the queue for it (many commits of one file in a raid, or a loaded host).
func TestStoreDeadlineFromLock(t *testing.T) {
	t.Parallel()
	s := openStore(t, t.TempDir(), fastDB{})
	// Room for the rename and fsyncs under the lock on a loaded host; the wait below is three times it.
	s.lockTimeout = 500 * time.Millisecond
	body := pngBytes(11)
	sum := fileHash(sha256.Sum256(body))
	tf, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tf.Write(body); err != nil {
		t.Fatal(err)
	}
	l := s.lock(sum)
	l.Lock()
	done := make(chan error, 2)
	go func() {
		_, err := tf.Commit(t.Context(), meta(1))
		done <- err
	}()
	go func() {
		_, err := s.evict(t.Context(), sum)
		done <- err
	}()
	// Both are queued on the lock well past the deadline; a waiter that hasn't reached the lock
	// yet only makes the test weaker, never flaky.
	time.Sleep(3 * s.lockTimeout)
	l.Unlock()
	for range 2 {
		if err := <-done; err != nil {
			t.Errorf("after waiting on the lock: %v", err)
		}
	}
}

func TestProbeError(t *testing.T) {
	t.Parallel()
	other := &fs.PathError{Op: "open", Path: "x", Err: syscall.EIO}
	for _, tt := range []struct {
		err, want error
	}{
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.ENOSPC}, nil},
		{&fs.PathError{Op: "mkdir", Path: "x", Err: syscall.EROFS}, ErrAttachDirNotWritable},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.EACCES}, ErrAttachDirNotWritable},
		{other, other},
	} {
		if got := probeError(tt.err); !errors.Is(got, tt.want) || (tt.want == nil && got != nil) {
			t.Errorf("probeError(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

func TestCreateTempExclusive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openStore(t, dir, nil)
	const x = "0123456789abcdef"
	mustMkdir(t, filepath.Join(dir, "01"))
	mustWrite(t, filepath.Join(dir, "01", ".tmp-"+x), "someone's")
	if tf, err := s.createTemp(x); err == nil {
		_ = tf.Discard()
		t.Fatal("createTemp opened an existing file")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "01", ".tmp-"+x)); err != nil || string(b) != "someone's" {
		t.Errorf("existing file %q, %v", b, err)
	}
}

func TestStoreEvict(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	dir := t.TempDir()
	s := openStore(t, dir, pool)
	body, other := pngBytes(5), pngBytes(6)
	for id, b := range map[uint64][]byte{1: body, 2: body, 3: other} {
		if _, err := commitBytes(t, s, id, b); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.evict(t.Context(), sha256.Sum256(body))
	if err != nil || n != 2 {
		t.Fatalf("evict = %d, %v; want 2 rows", n, err)
	}
	for _, id := range []uint64{1, 2} {
		if _, ok := readCopy(t, pool, id); ok {
			t.Errorf("row %d left", id)
		}
	}
	finals, _ := storedFiles(t, dir)
	if want := []string{fileHash(sha256.Sum256(other)).finalName()}; !slices.Equal(finals, want) {
		t.Errorf("files %v, want %v", finals, want)
	}
	if f, n := s.Totals(); f != 1 || n != int64(len(other)) {
		t.Errorf("totals %d, %d", f, n)
	}
	// Evicting a hash with no file is a no-op.
	if n, err := s.evict(t.Context(), sha256.Sum256(body)); err != nil || n != 0 {
		t.Errorf("second evict = %d, %v", n, err)
	}
}

// TestStoreConcurrentLinkUnlink commits and evicts one hash from many goroutines (run under
// -race): afterwards the file exists exactly when a stored row names it, and the totals agree.
func TestStoreConcurrentLinkUnlink(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	dir := t.TempDir()
	s := openStore(t, dir, pool)
	body := pngBytes(7)
	sum := fileHash(sha256.Sum256(body))
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := range 100 {
		wg.Go(func() {
			tf, err := s.Create()
			if err != nil {
				errs <- err
				return
			}
			if _, err := tf.Write(body); err != nil {
				errs <- err
				return
			}
			if _, err := tf.Commit(t.Context(), meta(uint64(100+i))); err != nil {
				errs <- err
			}
		})
		if i%3 == 0 {
			wg.Go(func() {
				if _, err := s.evict(t.Context(), sum); err != nil {
					errs <- err
				}
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	var stored int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM attachment_copies WHERE sha256 = $1 AND state = 'stored'`, sum[:]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	finals, temps := storedFiles(t, dir)
	if (stored > 0) != (len(finals) == 1) || len(temps) != 0 {
		t.Errorf("%d stored rows, files %v, temps %v", stored, finals, temps)
	}
	f, n := s.Totals()
	if want := int64(len(finals)); f != want || n != want*int64(len(body)) {
		t.Errorf("totals %d files, %d bytes; want %d files", f, n, want)
	}
}

func TestNotWritable(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.EROFS}, true},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.EACCES}, true},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.EPERM}, true},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.ENOENT}, false},
	} {
		if got := notWritable(tt.err); got != tt.want {
			t.Errorf("notWritable(%v) = %v", tt.err, got)
		}
	}
}
