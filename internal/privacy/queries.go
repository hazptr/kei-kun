package privacy

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// tablesWithRows tells which of tables hold any row. By hand: sqlc can't take a table's name as an
// argument. The names are the declarations', never input.
func tablesWithRows(ctx context.Context, q querier, tables []string) (map[string]bool, error) {
	held := make(map[string]bool, len(tables))
	if len(tables) == 0 {
		return held, nil
	}
	exists := make([]string, len(tables))
	found := make([]bool, len(tables))
	dest := make([]any, len(tables))
	for i, t := range tables {
		exists[i] = "EXISTS (SELECT 1 FROM " + pgx.Identifier{t}.Sanitize() + ")"
		dest[i] = &found[i]
	}
	if err := q.QueryRow(ctx, "SELECT "+strings.Join(exists, ", ")).Scan(dest...); err != nil {
		return nil, fmt.Errorf("look for kept data: %w", err)
	}
	for i, t := range tables {
		held[t] = found[i]
	}
	return held, nil
}
