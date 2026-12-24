package modlog

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"strings"
)

// swept is what a start's sweep found.
type swept struct {
	deleted int // files no stored row names, and temp files a crash left
	missing int // stored rows' files that aren't there: their rows read failed now
	foreign int // entries that aren't the store's, left alone
	stuck   int // the store's own that can't be read or deleted, left until they can
}

// sweep makes the directory and the rows agree and sets the totals from what is there. It touches
// only names the store makes, <2 hex>/<64 hex> and <2 hex>/.tmp-<16 hex>. It runs before anything
// else uses the store. An entry or a subdirectory that can't be read or deleted is logged and passed
// over: it must not keep every other file from being copied and deleted.
func (s *AttachmentStore) sweep(ctx context.Context, log *slog.Logger) (swept, error) {
	s.mu.Lock()
	s.files, s.bytes = 0, 0
	s.mu.Unlock()
	var res swept
	err := s.eachEntry(".", func(e fs.DirEntry) error {
		known := e.Name() == markerName || e.Name() == lostFound || (e.IsDir() && isHex(e.Name(), 2))
		if !known {
			res.foreign++
		}
		return nil
	})
	if err != nil {
		return swept{}, err
	}
	for first := range 256 {
		if err := ctx.Err(); err != nil {
			return swept{}, fmt.Errorf("sweep attachment directory: %w", err)
		}
		if err := s.sweepSub(ctx, byte(first), &res, log); err != nil {
			return swept{}, err
		}
	}
	return res, nil
}

// sweepSub sweeps the subdirectory of the hashes starting with first.
func (s *AttachmentStore) sweepSub(ctx context.Context, first byte, res *swept, log *slog.Logger) error {
	named, err := storedHashes(ctx, s.db, first)
	if err != nil {
		return err
	}
	sub := hex.EncodeToString([]byte{first})
	stuck := func(name string, err error) {
		res.stuck++
		log.WarnContext(ctx, "attachment file passed over", slog.String("name", sub+"/"+name), slog.Any("err", err))
	}
	err = s.eachEntry(sub, func(e fs.DirEntry) error {
		sum, own := ownFile(sub, e)
		if !own {
			res.foreign++
			return nil
		}
		if named[sum] {
			delete(named, sum)
			fi, serr := e.Info()
			if serr != nil {
				stuck(e.Name(), serr)
				return nil
			}
			s.addTotals(1, fi.Size())
			return nil
		}
		if rerr := s.root.Remove(sub + "/" + e.Name()); rerr != nil {
			stuck(e.Name(), rerr)
			if fi, serr := e.Info(); serr == nil && sum != (fileHash{}) { // a finished file: settle tries again
				s.addTotals(1, fi.Size())
				_ = s.mark(sum, rerr)
				s.strand(sum, fi.Size())
			}
			return nil
		}
		res.deleted++
		return nil
	})
	if err != nil {
		stuck("", err)
		return nil // what it holds isn't known, so no row is called missing
	}
	if len(named) == 0 {
		return nil
	}
	missing := make([][]byte, 0, len(named))
	for sum := range named {
		missing = append(missing, sum[:])
	}
	res.missing += len(missing)
	return failMissing(ctx, s.db, missing)
}

// ownFile reports whether an entry of the subdirectory sub is a file the store wrote, and the hash a
// finished one is named by; a temp file has none.
func ownFile(sub string, e fs.DirEntry) (sum fileHash, own bool) {
	name := e.Name()
	switch tmp, isTmp := strings.CutPrefix(name, ".tmp-"); {
	case !e.Type().IsRegular():
		return sum, false
	case isTmp:
		return sum, isHex(tmp, 16)
	case !isHex(name, 64) || name[:2] != sub:
		return sum, false
	}
	_, _ = hex.Decode(sum[:], []byte(name)) // isHex checked it
	return sum, true
}

// eachEntry calls fn for each entry of a directory in the store; one that doesn't exist has none.
func (s *AttachmentStore) eachEntry(dir string, fn func(fs.DirEntry) error) error {
	d, err := s.root.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read attachment directory: %w", err)
	}
	defer func() { _ = d.Close() }() // read-only
	for {
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			if ferr := fn(e); ferr != nil {
				return ferr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read attachment directory: %w", err)
		}
	}
}

// isHex reports whether s is n lower-case hex digits, as the store writes them.
func isHex(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789abcdef") == ""
}
