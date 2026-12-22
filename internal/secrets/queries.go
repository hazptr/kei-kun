package secrets

import (
	"context"
	"errors"
	"fmt"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/secrets/internal/queries"
)

// sealed is a secret as stored.
type sealed struct {
	keyID, nonce, text []byte
}

func putSecret(ctx context.Context, q db.DBTX, guild, by snowflake.ID, name string, s sealed) error {
	err := queries.New().PutSecret(ctx, q, queries.PutSecretParams{
		GuildID: db.ID64(guild), Name: name, KeyID: s.keyID, Nonce: s.nonce, Ciphertext: s.text, SetBy: db.ID64(by),
	})
	if err != nil {
		return fmt.Errorf("put secret %q: %w", name, err)
	}
	return nil
}

func getSecret(ctx context.Context, q db.DBTX, guild snowflake.ID, name string) (sealed, error) {
	r, err := queries.New().GetSecret(ctx, q, queries.GetSecretParams{GuildID: db.ID64(guild), Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return sealed{}, fmt.Errorf("get secret %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return sealed{}, fmt.Errorf("get secret %q: %w", name, err)
	}
	return sealed{keyID: r.KeyID, nonce: r.Nonce, text: r.Ciphertext}, nil
}

func deleteSecret(ctx context.Context, q db.DBTX, guild snowflake.ID, name string) error {
	if err := queries.New().DeleteSecret(ctx, q, queries.DeleteSecretParams{GuildID: db.ID64(guild), Name: name}); err != nil {
		return fmt.Errorf("delete secret %q: %w", name, err)
	}
	return nil
}
