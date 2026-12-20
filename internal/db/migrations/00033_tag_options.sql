-- owner: tags

-- +goose Up

-- ADR 0016 amendment tags-options. allowed_roles: the roles whose members may use the tag (empty:
-- everyone; holders of tags.manage always may). delete_call: a prefix call the tag answered is
-- deleted after the reply went out.
ALTER TABLE tags
    ADD COLUMN allowed_roles BIGINT[] NOT NULL DEFAULT '{}',
    ADD COLUMN delete_call   BOOLEAN  NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE tags DROP COLUMN delete_call, DROP COLUMN allowed_roles;
