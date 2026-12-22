-- owner: secrets

-- +goose Up

-- ADR 0026 §3. A credential an administrator connected on the dashboard, sealed with AES-256-GCM
-- under a key derived from DISCORD_TOKEN. key_id tells which key sealed it, so another token's row
-- is told from a damaged one; guild_id and name are bound into the ciphertext.
CREATE TABLE secrets (
    guild_id   BIGINT      NOT NULL,
    name       TEXT        NOT NULL,
    key_id     BYTEA       NOT NULL CHECK (octet_length(key_id) = 8),
    nonce      BYTEA       NOT NULL CHECK (octet_length(nonce) = 12),
    ciphertext BYTEA       NOT NULL,
    set_by     BIGINT      NOT NULL,
    set_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (guild_id, name)
);

-- +goose Down
DROP TABLE secrets;
