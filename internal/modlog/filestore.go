package modlog

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
)

const (
	// storeTimeout bounds one transaction on the files, its wait for the others included.
	storeTimeout = 30 * time.Second
	// deleteFiles is how many files one transaction deletes, so that storing one never waits long.
	deleteFiles = 50
	// filePart is how much of a file is in memory at once while it is served.
	filePart = 1 << 20
)

// CopyState is an attachment_copies row's state.
type CopyState string

// The states of ADR 0013 §16.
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
	Filename     string // shown and served as the download name
}

// cleanFilename is the filename as text Postgres takes: valid UTF-8 without NUL.
func (m CopyMeta) cleanFilename() string {
	return strings.ReplaceAll(strings.ToValidUTF8(m.Filename, "�"), "\x00", "")
}

// fileHash is a file's SHA-256, its key in attachment_files.
type fileHash [sha256.Size]byte

// filesDB is the pool, for transactions of the copies' own.
type filesDB interface {
	db.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// locked runs fn in a transaction under the files' lock. attachment_files holds exactly the files
// stored rows name: whoever stores one or deletes those without a row does it here.
func locked(ctx context.Context, d filesDB, fn func(q db.DBTX) error) error {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	err := pgx.BeginFunc(ctx, d, func(tx pgx.Tx) error {
		if err := lockFiles(ctx, tx); err != nil {
			return err
		}
		return fn(tx)
	})
	if err != nil {
		return fmt.Errorf("attachment files: %w", err)
	}
	return nil
}

// store writes body as the copy of m's attachment, or only the row for a file someone removed. An
// attachment that has a row keeps it.
func store(ctx context.Context, d filesDB, m CopyMeta, body []byte) error {
	sum, contentType := fileHash(sha256.Sum256(body)), http.DetectContentType(body)
	return locked(ctx, d, func(q db.DBTX) error { return storeFile(ctx, q, m, sum, contentType, body) })
}

// dropFiles deletes the files no stored row names.
func dropFiles(ctx context.Context, d filesDB) error {
	for {
		var n int64
		err := locked(ctx, d, func(q db.DBTX) (err error) {
			n, err = deleteUnnamedFiles(ctx, q, deleteFiles)
			return err
		})
		if err != nil || n < deleteFiles {
			return err
		}
	}
}

// removeFile refuses the file sum from now on, marks its rows removed and deletes it. It returns
// the rows it changed.
func removeFile(ctx context.Context, d filesDB, sum fileHash, guildID, by snowflake.ID) (n int64, err error) {
	err = locked(ctx, d, func(q db.DBTX) error {
		if n, err = removeAttachment(ctx, q, sum, guildID, by); err != nil {
			return err
		}
		_, err = deleteUnnamedFiles(ctx, q, 0)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// fileReader reads a stored file from the database part by part.
type fileReader struct {
	part func(first, n int) ([]byte, error)
	size int64
	off  int64
	buf  []byte // the bytes from off on that are read already
	err  error  // why a read failed, which http.ServeContent keeps to itself
}

// Read implements io.Reader.
func (f *fileReader) Read(p []byte) (int, error) {
	if f.off >= f.size {
		return 0, io.EOF
	}
	if len(f.buf) == 0 {
		f.buf, f.err = f.part(int(f.off), filePart)
		if f.err == nil && len(f.buf) == 0 {
			f.err = io.ErrUnexpectedEOF // deleted since
		}
		if f.err != nil {
			return 0, f.err
		}
	}
	n := copy(p, f.buf)
	f.buf, f.off = f.buf[n:], f.off+int64(n)
	return n, nil
}

// Seek implements io.Seeker.
func (f *fileReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += f.off
	case io.SeekEnd:
		offset += f.size
	}
	if offset < 0 {
		return 0, errors.New("seek before the file")
	}
	f.off, f.buf = offset, nil
	return offset, nil
}
