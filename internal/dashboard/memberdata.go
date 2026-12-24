package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// memberDataTimeout is what a deletion may take: some of its tables have no index by member.
const memberDataTimeout = time.Minute

// memberData deletes what the bot keeps about a member, with moderation their moderation history too
// (main's memberData). Called again it finds nothing, or what a failure left.
type memberData interface {
	Delete(ctx context.Context, member snowflake.ID, moderation bool) error
}

// deleteMemberData answers POST /api/members/{user}/delete-data, for anyone's ID: the bot may keep data
// of people who left or were never seen here. A deletion begun goes on when the viewer leaves.
func (d *Dashboard) deleteMemberData(w http.ResponseWriter, r *http.Request) error {
	member, ok := people.ParseID(r.PathValue("user"))
	if !ok {
		return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	var req DeleteMemberData
	if err := webapi.Decode(r.Body, &req); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	summary := msgAuditMemberData(member.String())
	if req.Moderation {
		summary = msgAuditMemberDataAll(member.String())
	}
	webapi.SetAuditSummary(r, d.serverText(summary))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), memberDataTimeout)
	defer cancel()
	if err := d.data.Delete(ctx, member, req.Moderation); err != nil {
		return fmt.Errorf("member %d: %w", member, err)
	}
	return writeJSON(w, struct{}{})
}
