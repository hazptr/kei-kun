package dashboard_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// fakeMemberData records the deletions asked for; err fails them.
type fakeMemberData struct {
	err   error
	asked []deletion
}

type deletion struct {
	member     snowflake.ID
	moderation bool
}

func (f *fakeMemberData) Delete(ctx context.Context, member snowflake.ID, moderation bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f.asked = append(f.asked, deletion{member, moderation})
	return f.err
}

// TestDeleteMemberDataRoute: POST /api/members/{user}/delete-data deletes for anyone's ID with
// dashboard.member_data, and refuses what isn't one.
func TestDeleteMemberDataRoute(t *testing.T) {
	t.Parallel()
	const member = snowflake.ID(1215000000000000061)
	path := "/api/members/" + member.String() + "/delete-data"
	admin := webapi.Viewer{UserID: 1, Name: "ann", Admin: true, Caps: []core.CapID{dashboard.CapMemberData, dashboard.CapUse}}
	for _, tt := range []struct {
		name, path, body string
		viewer           webapi.Viewer
		err              error
		wantCode         int
		want             []deletion
	}{
		{"data", path, `{"moderation":false}`, admin, nil, http.StatusOK, []deletion{{member, false}}},
		{"moderation too", path, `{"moderation":true}`, admin, nil, http.StatusOK, []deletion{{member, true}}},
		{"failed", path, `{"moderation":true}`, admin, errors.New("boom"), http.StatusInternalServerError, []deletion{{member, true}}},
		{"files left", path, `{"moderation":false}`, admin, fmt.Errorf("x: %w", dashboard.ErrFilesLeft), http.StatusOK, []deletion{{member, false}}},
		{"no ID", "/api/members/ann/delete-data", `{"moderation":true}`, admin, nil, http.StatusNotFound, nil},
		{"bad body", path, `{"all":true}`, admin, nil, http.StatusBadRequest, nil},
		{
			"staff", path, `{"moderation":false}`,
			webapi.Viewer{UserID: 2, Name: "bob", Caps: []core.CapID{dashboard.CapUse, dashboard.CapFeatures}},
			nil, http.StatusForbidden, nil,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			data := &fakeMemberData{err: tt.err}
			d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) { deps.MemberData = data }})
			dashboard.SetGate(d, allow(tt.viewer))
			rec := do(t, d, http.MethodPost, tt.path, strings.NewReader(tt.body))
			if rec.Code != tt.wantCode {
				t.Errorf("status %d %s, want %d", rec.Code, rec.Body, tt.wantCode)
			}
			if left := errors.Is(tt.err, dashboard.ErrFilesLeft); rec.Code == http.StatusOK && left != strings.Contains(rec.Body.String(), "some files") {
				t.Errorf("answer %s, files left: %v", rec.Body, left)
			}
			if len(data.asked) != len(tt.want) || len(tt.want) == 1 && data.asked[0] != tt.want[0] {
				t.Errorf("deleted %v, want %v", data.asked, tt.want)
			}
		})
	}
}

// TestDeleteMemberAudit: a deletion takes the member's ID, whole, out of what staff did, and leaves the
// record of the deletions.
func TestDeleteMemberAudit(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	const member = snowflake.ID(121500000000000006)
	add := func(user snowflake.ID, route, summary string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO dashboard_audit (guild_id, user_id, method, route, status, summary, at)
			VALUES (1, $1, 'POST', $2, 200, $3, now())`, db.ID64(user), route, summary); err != nil {
			t.Fatal(err)
		}
	}
	add(7, "/x", "Banned 121500000000000006 (121500000000000006).")
	add(7, "/x", "Banned 1215000000000000061")
	add(7, dashboard.PathMemberData, "Deleted the data of 121500000000000006")
	add(member, "/x", "saved")
	add(member, "/auth/callback", "Sign-in refused")
	if err := dashboard.DeleteMember(t.Context(), pool, member); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := pool.QueryRow(t.Context(), `SELECT string_agg(summary, '|' ORDER BY id) FROM dashboard_audit`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "Banned — (—).|Banned 1215000000000000061|Deleted the data of 121500000000000006|saved"; got != want {
		t.Errorf("summaries %q, want %q", got, want)
	}
}
