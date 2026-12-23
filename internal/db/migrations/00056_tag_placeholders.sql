-- owner: tags

-- +goose Up

-- ADR 0016 amendment tags-placeholders. {date}, {args_url}, a default in {args:…} and {random:…|…}
-- are placeholders from here on. A stored tag holding one as plain text keeps its output: a tag
-- flagged for review sends them as written, until an edit clears the flag.
UPDATE tags SET review = true, review_notes = ARRAY['template syntax']
WHERE NOT review
  AND concat_ws(' ', content, embed::text)
      ~ '\{(date|args_url|args(_url)?:[^{}\n]*|random:[^{}\n]*\|[^{}\n]*)\}';

-- +goose Down

-- The flag stays: it can't be told from an import's, and changes nothing without the placeholders.
SELECT 1;
