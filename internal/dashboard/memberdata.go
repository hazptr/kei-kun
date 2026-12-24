package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// memberDataTimeout is what a deletion may take: some of its tables have no index by member.
const memberDataTimeout = time.Minute

// ErrFilesLeft is a deletion that deleted everything but some copied files.
var ErrFilesLeft = errors.New("files left")

// memberData deletes what the bot keeps about a member, with moderation their moderation history too
// (main's memberData). Called again it finds nothing, or what a failure left.
type memberData interface {
	Delete(ctx context.Context, member snowflake.ID, moderation bool) error
}

// deleteMemberData answers POST /api/members/{user}/delete-data, for anyone's ID: the bot may keep data
// of people who left or were never seen here. Files left over are a problem in the answer, not a
// failure: the rows are gone. A deletion begun goes on when the viewer leaves.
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
	var out DeletedMemberData
	err := d.data.Delete(ctx, member, req.Moderation)
	switch {
	case errors.Is(err, ErrFilesLeft):
		d.log.ErrorContext(r.Context(), "member data deleted but files", slog.Uint64("user", uint64(member)), slog.Any("err", err))
		webapi.SetAuditSummary(r, d.serverText(msgAuditMemberDataFiles(summary)))
		out.Problem = d.locales.ForRequest(r).Text(msgMemberDataFiles())
	case err != nil:
		return fmt.Errorf("member %d: %w", member, err)
	}
	return writeJSON(w, out)
}
