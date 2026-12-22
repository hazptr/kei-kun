// Package secrets stores credentials an administrator connects on the dashboard (ADR 0026 §3),
// sealed with AES-256-GCM under a key derived from the process's own secret, DISCORD_TOKEN. The key
// is in no dump: a database copy alone opens nothing. With another Discord token the stored
// secrets can't be read and have to be connected again.
package secrets

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
)

const (
	// keyInfo and keyIDInfo are the HKDF infos of the key and of its ID.
	keyInfo   = "kei-kun secrets v1"
	keyIDInfo = "kei-kun secrets v1 key id"
	keyLen    = 32
	keyIDLen  = 8
)

var (
	// ErrNotFound is a name with no secret.
	ErrNotFound = errors.New("no such secret")
	// ErrOtherKey is a secret sealed under another key: DISCORD_TOKEN changed since.
	ErrOtherKey = errors.New("secret sealed with another key")
	// ErrDamaged is a secret this key sealed that no longer opens: the row was changed, or moved
	// to another name or server.
	ErrDamaged = errors.New("secret damaged")
	// errName is a name not of the form module.name.
	errName = errors.New("bad secret name")
)

// namePattern is a secret's name: the owning module's, a dot, and what it is.
var namePattern = regexp.MustCompile(`^[a-z0-9-]+\.[a-z0-9_]+$`)

// Store seals and opens one server's secrets.
type Store struct {
	guild snowflake.ID
	aead  cipher.AEAD
	keyID []byte
}

// New returns guild's store, its key derived from secret (DISCORD_TOKEN).
func New(guild snowflake.ID, secret string) (*Store, error) {
	if secret == "" {
		return nil, errors.New("secrets: no secret to derive the key from")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, keyInfo, keyLen)
	if err != nil {
		return nil, fmt.Errorf("secrets: derive key: %w", err)
	}
	id, err := hkdf.Key(sha256.New, []byte(secret), nil, keyIDInfo, keyIDLen)
	if err != nil {
		return nil, fmt.Errorf("secrets: derive key ID: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	return &Store{guild: guild, aead: aead, keyID: id}, nil
}

// bound is the additional data of a secret: a row opens only under its own server and name.
func (s *Store) bound(name string) []byte { return []byte(s.guild.String() + "|" + name) }

// Put stores v under name, replacing what is there; by is who set it.
func (s *Store) Put(ctx context.Context, q db.DBTX, name string, v Value, by snowflake.ID) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("put secret %q: %w", name, errName)
	}
	nonce := make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce) // crypto/rand.Read never fails
	return putSecret(ctx, q, s.guild, by, name, sealed{
		keyID: s.keyID, nonce: nonce, text: s.aead.Seal(nil, nonce, []byte(v.Reveal()), s.bound(name)),
	})
}

// Get opens the secret of name: ErrNotFound without one, ErrOtherKey or ErrDamaged when it can't
// be opened.
func (s *Store) Get(ctx context.Context, q db.DBTX, name string) (Value, error) {
	row, err := getSecret(ctx, q, s.guild, name)
	if err != nil {
		return Value{}, err
	}
	if !bytes.Equal(row.keyID, s.keyID) {
		return Value{}, fmt.Errorf("open secret %q: %w", name, ErrOtherKey)
	}
	if len(row.nonce) != s.aead.NonceSize() {
		return Value{}, fmt.Errorf("open secret %q: %w", name, ErrDamaged)
	}
	text, err := s.aead.Open(nil, row.nonce, row.text, s.bound(name))
	if err != nil {
		return Value{}, fmt.Errorf("open secret %q: %w", name, ErrDamaged)
	}
	return NewValue(string(text)), nil
}

// Delete removes the secret of name, if there is one.
func (s *Store) Delete(ctx context.Context, q db.DBTX, name string) error {
	return deleteSecret(ctx, q, s.guild, name)
}
