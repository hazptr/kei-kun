package modlog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/db"
)

// The attachment directory's layout (ADR 0013 §16). Every name the store opens is built here from
// a hash or from its own random bytes, never from anything Discord or a member sent, and every
// open goes through an os.Root, so neither a crafted name nor a symlink planted in the directory
// reaches outside it.
const (
	// markerName marks a directory as the store's. A non-empty directory without it is refused.
	markerName = ".kei-kun-attachments"
	// lostFound is a fresh filesystem's own entry, ignored when judging a directory empty.
	lostFound = "lost+found"
	// sniffLen is how much of a file http.DetectContentType reads.
	sniffLen = 512
	// filePerm and dirPerm: only the bot's user reads the copies.
	filePerm = 0o600
	dirPerm  = 0o700
)

// lockedDBTimeout bounds the database statements run under a hash's lock, so a slow database
// holds one of the 256 locks for at most this long.
const lockedDBTimeout = 5 * time.Second

// markerText is the marker file's content: a pointer for whoever finds the directory.
const markerText = "kei-kun attachment copies (ADR 0013); files are named by their SHA-256\n"

// Why copies are off: the attachment directory unset or unusable. The texts reach the log and the
// health row.
var (
	ErrAttachDirUnset       = errors.New("attachment directory not set")
	ErrAttachDirMissing     = errors.New("attachment directory missing")
	ErrAttachDirNotDir      = errors.New("attachment directory not a directory")
	ErrAttachDirForeign     = errors.New("attachment directory not empty and has no marker")
	ErrAttachDirNotWritable = errors.New("attachment directory not writable")
)

// errUnlink is a file that couldn't be deleted. Its rows are gone and it is loose, so whoever deletes
// several goes on with the next.
var errUnlink = errors.New("unlink attachment file")

// ErrCopyExists is a commit for an attachment that already has a row: nothing changed.
var ErrCopyExists = errors.New("attachment already recorded")

// CopyState is an attachment_copies row's state.
type CopyState string

// The states of ADR 0013 §16. A stored row whose file is gone from the disk reads failed.
const (
	CopyStored   CopyState = "stored"
	CopyTooLarge CopyState = "too_large"
	CopySkipped  CopyState = "skipped"
	CopyFailed   CopyState = "failed"
	CopyGone     CopyState = "gone"
	CopyRemoved  CopyState = "removed"
)

// CopyMeta is what a copy's row says about the attachment besides the file.
type CopyMeta struct {
	AttachmentID snowflake.ID
	GuildID      snowflake.ID
	MessageID    snowflake.ID
	AuthorID     snowflake.ID
	Filename     string // Discord's, shown and served as the download name; never a path here
}

// cleanFilename is the filename as text Postgres takes: valid UTF-8 without NUL.
func (m CopyMeta) cleanFilename() string {
	return strings.ReplaceAll(strings.ToValidUTF8(m.Filename, "�"), "\x00", "")
}

// fileHash is a file's SHA-256, its only name in the store.
type fileHash [sha256.Size]byte

// finalName is the file's path inside the directory: <2 hex>/<64 hex>.
func (h fileHash) finalName() string {
	x := hex.EncodeToString(h[:])
	return x[:2] + "/" + x
}

// AttachmentStore owns the attachment directory (ADR 0013 §16): content-addressed files written
// atomically, deduplicated by hash, and the in-memory totals the budget reads: the files the store
// linked and hasn't unlinked, whatever their rows. A file is linked and unlinked only under its
// hash's lock, together with the rows that name it, so a link and an unlink of one file never
// interleave. The database work under a lock has its own deadline (lockedDBTimeout). No caller may
// hold a transaction across a call (the store writes through its own pool, so a caller's open
// transaction could wait on a lock the store holds) or call it from a gateway handler.
type AttachmentStore struct {
	root *os.Root
	db   db.DBTX
	// locks are the per-hash locks, picked by the hash's first byte. Unlike a state mutex they are
	// held across the database and the filesystem: that is what keeps a file and its rows in step.
	locks [256]sync.Mutex

	// lockTimeout is lockedDBTimeout; tests shorten it.
	lockTimeout time.Duration

	mu    sync.Mutex // guards files, bytes and loose
	files int64
	bytes int64
	// loose are the files whose rows and file may be out of step: a delete or an insert failed half-way.
	// settle puts them right; a crash is the start sweep's. The value is the size of a file that
	// couldn't be deleted, else 0.
	loose map[fileHash]int64
}

// OpenAttachmentStore opens dir as the attachment directory. It is refused, with copies off and
// nothing in it touched, when unset, missing, not a directory, not writable, or not empty without
// the marker (a wrong mount never loses someone else's files); an empty directory, lost+found
// aside, gets the marker. The totals start at zero until the start sweep sets them.
func OpenAttachmentStore(dir string, q db.DBTX) (*AttachmentStore, error) {
	if dir == "" {
		return nil, ErrAttachDirUnset
	}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrAttachDirMissing
	case err != nil:
		return nil, fmt.Errorf("attachment directory: %w", err)
	case !fi.IsDir():
		return nil, ErrAttachDirNotDir
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open attachment directory: %w", err)
	}
	s := &AttachmentStore{root: root, db: q, lockTimeout: lockedDBTimeout, loose: map[fileHash]int64{}}
	if err := s.claim(); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// Close releases the directory.
func (s *AttachmentStore) Close() error {
	if err := s.root.Close(); err != nil {
		return fmt.Errorf("close attachment directory: %w", err)
	}
	return nil
}

// claim checks the marker, writing it into an empty directory, then that a file can be written.
func (s *AttachmentStore) claim() error {
	fi, err := s.root.Lstat(markerName)
	switch {
	case err == nil && !fi.Mode().IsRegular():
		return ErrAttachDirForeign
	case errors.Is(err, fs.ErrNotExist):
		empty, rerr := s.empty()
		if rerr != nil {
			return rerr
		}
		if !empty {
			return ErrAttachDirForeign
		}
		if werr := s.writeMarker(); werr != nil {
			return werr
		}
	case err != nil:
		return fmt.Errorf("attachment directory marker: %w", err)
	}
	return s.probe()
}

// empty reports whether the directory has no entry but lost+found (a directory).
func (s *AttachmentStore) empty() (bool, error) {
	d, err := s.root.Open(".")
	if err != nil {
		return false, fmt.Errorf("read attachment directory: %w", err)
	}
	defer func() { _ = d.Close() }() // read-only
	for {
		entries, err := d.ReadDir(16)
		for _, e := range entries {
			if e.Name() != lostFound || !e.IsDir() {
				return false, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("read attachment directory: %w", err)
		}
	}
}

func (s *AttachmentStore) writeMarker() error {
	f, err := s.root.OpenFile(markerName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePerm)
	if notWritable(err) {
		return ErrAttachDirNotWritable
	} else if err != nil {
		return fmt.Errorf("write attachment directory marker: %w", err)
	}
	_, err = f.WriteString(markerText)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = s.syncDir(".")
	}
	if err != nil {
		return fmt.Errorf("write attachment directory marker: %w", err)
	}
	return nil
}

// probe creates and deletes a temp file, as a download would: a read-only volume or one owned by
// another user is found at start, not at the first download.
func (s *AttachmentStore) probe() error {
	t, err := s.Create()
	if err != nil {
		return probeError(err)
	}
	if err := t.Discard(); err != nil {
		return err
	}
	_ = s.root.Remove(t.name[:2]) // only when empty: a subdirectory in use stays
	return nil
}

// probeError is what the write probe's failure means for the open: nil for a full volume, which
// is still the store's (eviction and serving have to work on it; the disk floor pauses downloads
// until there is room).
func probeError(err error) error {
	switch {
	case notWritable(err):
		return ErrAttachDirNotWritable
	case errors.Is(err, syscall.ENOSPC):
		return nil
	}
	return err
}

// notWritable reports a refused write: permissions, or a read-only filesystem.
func notWritable(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS)
}

// ensureSub creates a subdirectory if missing and makes its entry durable in the root, so a crash
// can't keep a file whose directory is lost.
func (s *AttachmentStore) ensureSub(sub string) error {
	_, err := s.root.Lstat(sub)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if merr := s.root.Mkdir(sub, dirPerm); merr != nil && !errors.Is(merr, fs.ErrExist) {
			return fmt.Errorf("create attachment subdirectory: %w", merr)
		}
	case err != nil:
		return fmt.Errorf("stat attachment subdirectory: %w", err)
	}
	// Synced every time: another goroutine may have just created it and not synced it yet.
	// Anything at sub but a directory fails the open or rename through it.
	return s.syncDir(".")
}

// syncDir makes a directory's entries durable after a create or rename in it.
func (s *AttachmentStore) syncDir(name string) error {
	d, err := s.root.Open(name)
	if err != nil {
		return fmt.Errorf("open %s: %w", name, err)
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("sync %s: %w", name, err)
	}
	return nil
}

// Totals are the distinct files linked and their bytes.
func (s *AttachmentStore) Totals() (files, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files, s.bytes
}

func (s *AttachmentStore) addTotals(files, bytes int64) {
	s.mu.Lock()
	s.files += files
	s.bytes += bytes
	s.mu.Unlock()
}

// mark notes sum as loose when err says a change to its file and rows didn't finish, and returns err.
func (s *AttachmentStore) mark(sum fileHash, err error) error {
	if err != nil {
		s.mu.Lock()
		if _, ok := s.loose[sum]; !ok {
			s.loose[sum] = 0
		}
		s.mu.Unlock()
	}
	return err
}

// strand notes the size of a loose file that couldn't be deleted.
func (s *AttachmentStore) strand(sum fileHash, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.loose[sum]; ok {
		s.loose[sum] = size
	}
}

// evictableBytes are the totals' bytes without the files that couldn't be deleted: dropping others
// to make up for those would cost every copy on a disk that turned read-only.
func (s *AttachmentStore) evictableBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.bytes
	for _, size := range s.loose {
		n -= size
	}
	return n
}

// settle deletes the loose files no stored row names, each under its lock. One it can't settle stays
// for the next time; a failed statement or an ended context leaves the rest for it too.
func (s *AttachmentStore) settle(ctx context.Context) error {
	s.mu.Lock()
	sums := slices.Collect(maps.Keys(s.loose))
	s.mu.Unlock()
	var stuck error
	n := 0
	for _, sum := range sums {
		err := s.drop(ctx, sum, nil)
		if err != nil && !errors.Is(err, errUnlink) {
			return err
		}
		if err != nil {
			stuck = err
			n++
		}
	}
	if n > 0 {
		return fmt.Errorf("%d attachment files can't be deleted, the last: %w", n, stuck)
	}
	return nil
}

func (s *AttachmentStore) lock(sum fileHash) *sync.Mutex { return &s.locks[sum[0]] }

// TempFile is a download in progress: written to <2 hex>/.tmp-<16 hex> while hashing, then
// committed under its hash or discarded. It is used by one goroutine.
type TempFile struct {
	s    *AttachmentStore
	f    *os.File
	name string
	h    hash.Hash
	n    int64
	head []byte // the first sniffLen bytes, for the content type
	done bool
}

// Create starts a temp file, in the subdirectory its random name picks: the hash and so the final
// subdirectory aren't known yet.
func (s *AttachmentStore) Create() (*TempFile, error) {
	var b [8]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	return s.createTemp(hex.EncodeToString(b[:]))
}

// createTemp creates the temp file named for x (16 hex digits), never one that exists.
func (s *AttachmentStore) createTemp(x string) (*TempFile, error) {
	sub := x[:2]
	if err := s.ensureSub(sub); err != nil {
		return nil, err
	}
	name := sub + "/.tmp-" + x
	f, err := s.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, filePerm)
	if err != nil {
		return nil, fmt.Errorf("create attachment temp file: %w", err)
	}
	return &TempFile{s: s, f: f, name: name, h: sha256.New()}, nil
}

var _ cdnfetch.Sink = (*TempFile)(nil)

// Write implements io.Writer, hashing as it writes.
func (t *TempFile) Write(p []byte) (int, error) {
	n, err := t.f.Write(p)
	t.h.Write(p[:n])
	if len(t.head) < sniffLen {
		t.head = append(t.head, p[:min(n, sniffLen-len(t.head))]...)
	}
	t.n += int64(n)
	if err != nil {
		return n, fmt.Errorf("write attachment temp file: %w", err)
	}
	return n, nil
}

// Reset empties the file for a retried download.
func (t *TempFile) Reset() error {
	if err := t.f.Truncate(0); err != nil {
		return fmt.Errorf("truncate attachment temp file: %w", err)
	}
	if _, err := t.f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind attachment temp file: %w", err)
	}
	t.h.Reset()
	t.n, t.head = 0, t.head[:0]
	return nil
}

// Size is the bytes written so far.
func (t *TempFile) Size() int64 { return t.n }

// Discard closes and deletes the temp file; after Commit it does nothing.
func (t *TempFile) Discard() error {
	if t.done {
		return nil
	}
	t.done = true
	err := t.f.Close()
	if rerr := t.s.root.Remove(t.name); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		err = errors.Join(err, rerr)
	}
	if err != nil {
		return fmt.Errorf("discard attachment temp file: %w", err)
	}
	return nil
}

// Commit makes the temp file the copy of m's attachment: it syncs it, then under the hash's lock
// refuses a removed hash (the temp file goes, the row is removed), renames it onto its final name
// unless that exists already (dedupe), and inserts the stored row. It returns the state written.
// The temp file is gone afterwards whatever the outcome. An attachment that already has a row is
// ErrCopyExists, the existing row left as it was.
func (t *TempFile) Commit(ctx context.Context, m CopyMeta) (CopyState, error) {
	if t.done {
		return "", errors.New("commit attachment: temp file already closed")
	}
	if err := t.f.Sync(); err != nil {
		return "", errors.Join(fmt.Errorf("sync attachment temp file: %w", err), t.Discard())
	}
	if err := t.f.Close(); err != nil {
		t.done = true
		_ = t.s.root.Remove(t.name) // best effort: the close error is the one returned
		return "", fmt.Errorf("close attachment temp file: %w", err)
	}
	var sum fileHash
	t.h.Sum(sum[:0])
	row := copyRow{meta: m, state: CopyStored, sha256: sum[:], size: t.n, contentType: http.DetectContentType(t.head)}

	l := t.s.lock(sum)
	l.Lock()
	defer l.Unlock()
	// The deadline starts once the lock is held: it bounds the database time under the lock, not
	// the wait for it, which grows with every commit of one hash queued ahead (a raid's file).
	ctx, cancel := context.WithTimeout(ctx, t.s.lockTimeout)
	defer cancel()
	state, err := t.commitLocked(ctx, sum, row)
	t.done = true
	if errors.Is(err, ErrCopyExists) && !errors.Is(err, errUnlink) {
		return state, err // nothing changed
	}
	return state, t.s.mark(sum, err)
}

// commitLocked is Commit's part under the hash's lock; the temp file is closed.
func (t *TempFile) commitLocked(ctx context.Context, sum fileHash, row copyRow) (CopyState, error) {
	s := t.s
	removed, err := attachmentRemoved(ctx, s.db, sum)
	if err != nil {
		return "", errors.Join(err, s.removeTemp(t.name))
	}
	if removed {
		if rerr := s.removeTemp(t.name); rerr != nil {
			return "", rerr
		}
		row.state = CopyRemoved
		return s.insert(ctx, row)
	}
	linked, err := s.link(t.name, sum)
	if errors.Is(err, errUnlink) {
		s.addTotals(1, row.size) // still on the disk
	}
	if err != nil {
		return "", errors.Join(err, s.removeTemp(t.name))
	}
	if linked {
		// Counted as it reaches the disk: the totals are files on disk, whatever the insert does.
		s.addTotals(1, row.size)
	}
	ok, err := insertCopy(ctx, s.db, row)
	if err != nil {
		// The insert may have committed all the same (a connection lost after COMMIT): the file
		// stays rather than a stored row losing its file; settle looks again.
		return "", err
	}
	if !ok {
		if linked {
			// The file wasn't there before this commit, so no row has it: take it away again.
			return "", errors.Join(ErrCopyExists, s.unlinkLocked(sum, row.size, true))
		}
		return "", ErrCopyExists
	}
	return CopyStored, nil
}

func (s *AttachmentStore) insert(ctx context.Context, row copyRow) (CopyState, error) {
	ok, err := insertCopy(ctx, s.db, row)
	switch {
	case err != nil:
		return "", err
	case !ok:
		return "", ErrCopyExists
	}
	return row.state, nil
}

func (s *AttachmentStore) removeTemp(name string) error {
	if err := s.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove attachment temp file: %w", err)
	}
	return nil
}

// link renames the temp file onto sum's final name unless a file is there (dedupe: the temp file
// goes); linked says which. Called under sum's lock. Anything at the final name but a regular file
// is refused.
func (s *AttachmentStore) link(tmp string, sum fileHash) (linked bool, err error) {
	final := sum.finalName()
	fi, err := s.root.Lstat(final)
	switch {
	case err == nil && fi.Mode().IsRegular():
		return false, s.removeTemp(tmp)
	case err == nil:
		return false, fmt.Errorf("attachment file %s: not a regular file", final)
	case !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("stat attachment file: %w", err)
	}
	sub := final[:2]
	if err := s.ensureSub(sub); err != nil {
		return false, err
	}
	if err := s.root.Rename(tmp, final); err != nil {
		return false, fmt.Errorf("link attachment file: %w", err)
	}
	if err := s.syncDir(sub); err != nil {
		// Not durable: undone, so no file stays that no row names.
		return false, errors.Join(err, s.unlinkLocked(sum, 0, false))
	}
	return true, nil
}

// unlinkLocked deletes sum's file, called under its lock once no stored row names it. size is
// the file's size for the totals; counted says whether the totals hold it.
func (s *AttachmentStore) unlinkLocked(sum fileHash, size int64, counted bool) error {
	err := s.root.Remove(sum.finalName())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errUnlink, err)
	}
	if counted {
		s.addTotals(-1, -size)
	}
	return nil
}

// evict deletes every stored row of sum's file and then the file, under its lock: the budget's
// eviction. It returns the rows deleted.
func (s *AttachmentStore) evict(ctx context.Context, sum fileHash) (int64, error) {
	l := s.lock(sum)
	l.Lock()
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(ctx, s.lockTimeout) // from the lock, as in Commit
	defer cancel()
	n, err := deleteStoredCopies(ctx, s.db, sum)
	if err != nil {
		return 0, s.mark(sum, err)
	}
	return n, s.mark(sum, s.unlinkPresent(sum))
}

// drop deletes the rows ids of sum's file, and the file once no stored row names it.
func (s *AttachmentStore) drop(ctx context.Context, sum fileHash, ids []int64) error {
	l := s.lock(sum)
	l.Lock()
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(ctx, s.lockTimeout) // from the lock, as in Commit
	defer cancel()
	return s.mark(sum, s.dropLocked(ctx, sum, ids))
}

func (s *AttachmentStore) dropLocked(ctx context.Context, sum fileHash, ids []int64) error {
	if len(ids) > 0 {
		if err := deleteCopies(ctx, s.db, ids); err != nil {
			return err
		}
	}
	stored, err := attachmentStored(ctx, s.db, sum)
	if err != nil {
		return err
	}
	if !stored {
		if uerr := s.unlinkPresent(sum); uerr != nil {
			return uerr
		}
	}
	s.mu.Lock()
	delete(s.loose, sum) // in step again
	s.mu.Unlock()
	return nil
}

// unlinkPresent deletes sum's file if it is there, whatever its size, under its lock once no
// stored row names it.
func (s *AttachmentStore) unlinkPresent(sum fileHash) error {
	fi, err := s.root.Lstat(sum.finalName())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("%w: stat: %w", errUnlink, err)
	case !fi.Mode().IsRegular():
		return fmt.Errorf("%w: %s: not a regular file", errUnlink, sum.finalName())
	}
	return s.unlinkLocked(sum, fi.Size(), true)
}

// Record writes the row of an attachment that wasn't stored: too_large, skipped, failed or gone,
// with the size when known (-1 otherwise). An attachment that already has a row is ErrCopyExists.
func (s *AttachmentStore) Record(ctx context.Context, m CopyMeta, state CopyState, size int64) error {
	switch state {
	case CopyTooLarge, CopySkipped, CopyFailed, CopyGone:
	default:
		return fmt.Errorf("record attachment %d: state %q needs a file", m.AttachmentID, state)
	}
	_, err := s.insert(ctx, copyRow{meta: m, state: state, size: size})
	return err
}
