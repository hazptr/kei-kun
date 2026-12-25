-- owner: binding

-- +goose Up

-- Written and never read: binding_log has when the server was bound.
ALTER TABLE binding DROP COLUMN bound_at;

-- +goose Down

ALTER TABLE binding ADD COLUMN bound_at TIMESTAMPTZ NOT NULL DEFAULT now();
