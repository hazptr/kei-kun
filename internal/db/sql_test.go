package db

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsUnique(t *testing.T) {
	t.Parallel()
	refused := fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505", ConstraintName: "one_idx"})
	for _, tt := range []struct {
		err   error
		index string
		want  bool
	}{
		{refused, "", true},
		{refused, "one_idx", true},
		{refused, "other_idx", false},
		{&pgconn.PgError{Code: "23503", ConstraintName: "one_idx"}, "", false},
		{errors.New("23505"), "", false},
		{nil, "", false},
	} {
		if got := IsUnique(tt.err, tt.index); got != tt.want {
			t.Errorf("IsUnique(%v, %q) = %v", tt.err, tt.index, got)
		}
	}
}

func TestEscapeLike(t *testing.T) {
	t.Parallel()
	if got := EscapeLike(`a%b_c\`); got != `a\%b\_c\\` {
		t.Errorf("EscapeLike = %s", got)
	}
}
