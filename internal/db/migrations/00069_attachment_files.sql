-- owner: modlog

-- +goose Up

-- The copied files (ADR 0013 §16), each once however often it was posted: there while an attachment_copies row
-- is stored with its hash, and gone in the transaction that ends that. No foreign key: a dump leaves the contents
-- out, and the rows without one read failed from the next start on.
CREATE TABLE attachment_files (
    sha256  BYTEA PRIMARY KEY CHECK (octet_length(sha256) = 32),
    content BYTEA NOT NULL
) WITH (
    -- The room of deleted files is used again only once vacuumed: at 5% dead instead of 20%.
    toast.autovacuum_vacuum_scale_factor = 0.05
);
-- EXTERNAL: images and videos don't compress, and a part is read without the rest. No statistics: small files
-- would be in them.
ALTER TABLE attachment_files ALTER COLUMN content SET STORAGE EXTERNAL, ALTER COLUMN content SET STATISTICS 0;

-- +goose Down

DROP TABLE IF EXISTS attachment_files;
