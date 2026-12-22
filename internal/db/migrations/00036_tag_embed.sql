-- owner: tags

-- +goose Up

-- ADR 0016 amendment tags-carl. embed (in 00004, unused until now): the tag's one embed, a subset
-- of Discord's embed object, validated by the tags package; NULL: none. review_notes: why an
-- imported body needs review (the Carl import's reasons, or "template syntax"); cleared with
-- review by an edit.
ALTER TABLE tags
    ADD CONSTRAINT tags_embed_object CHECK (embed IS NULL OR jsonb_typeof(embed) = 'object'),
    ADD COLUMN review_notes TEXT[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE tags DROP COLUMN review_notes, DROP CONSTRAINT tags_embed_object;
