-- owner: autoresp

-- +goose Up

-- ADR 0023, amendment autoresp-tag: a rule answers with its own text or with a tag, by its ID. No
-- foreign key: the tags are another module's, and a rule outlives its tag. The IDs come from a
-- sequence, so a deleted tag's never names another.
ALTER TABLE autoresponses
    ALTER COLUMN response_text DROP NOT NULL,
    ADD COLUMN response_tag_id BIGINT,
    ADD CONSTRAINT autoresponses_response_check CHECK (num_nonnulls(response_text, response_tag_id) = 1);

-- +goose Down

-- A rule that answered with a tag has nothing left to say: off, its text empty.
ALTER TABLE autoresponses DROP CONSTRAINT autoresponses_response_check;
UPDATE autoresponses SET response_text = '', enabled = false WHERE response_text IS NULL;
ALTER TABLE autoresponses
    DROP COLUMN response_tag_id,
    ALTER COLUMN response_text SET NOT NULL;
