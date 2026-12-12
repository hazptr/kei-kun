-- owner: binding

-- +goose Up

-- The one server the bot serves (ADR 0012 §1): at most one row. 0 is never a server.
CREATE TABLE binding (
    one      BOOLEAN     PRIMARY KEY DEFAULT true CHECK (one),
    guild_id BIGINT      NOT NULL CHECK (guild_id <> 0),
    via      TEXT        NOT NULL CHECK (via IN ('join', 'adopt')),
    bound_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Every bind, adoption and unbind.
CREATE TABLE binding_log (
    id       BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    action   TEXT        NOT NULL CHECK (action IN ('bound', 'adopted', 'unbound')),
    guild_id BIGINT      NOT NULL
);

-- +goose Down
DROP TABLE binding_log;
DROP TABLE binding;
