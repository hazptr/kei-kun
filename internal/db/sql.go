package db

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// uniqueViolation is unique_violation: a second row under a unique index.
const uniqueViolation = "23505"

// IsUnique reports whether err is Postgres refusing a second row under a unique index: index, or any for "".
func IsUnique(err error, index string) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == uniqueViolation && (index == "" || pgErr.ConstraintName == index)
}

// EscapeLike escapes LIKE's and ILIKE's wildcards (% and _) and their escape character (\) in s.
func EscapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
