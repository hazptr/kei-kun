package cases

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// How a temporary ban ended.
const (
	EndOver      = "over"      // its time ran out and the bot lifted it
	EndLifted    = "lifted"    // lifted before that, by the bot's unban or outside the bot
	EndChanged   = "changed"   // it got another end, recorded by the later case
	EndPermanent = "permanent" // another ban replaced it
)

// End is how a temporary ban ended (Close).
type End struct {
	How  string // one of the End constants
	Case int    // the number of the case that ended it; 0 for none
}

// The keys of cases.extra an End is stored under.
const (
	extraEnded     = "ended"
	extraEndedCase = "ended_case"
)

// takeEnd takes the End out of a case's extra; the zero End without one.
func takeEnd(extra map[string]any) End {
	how, _ := extra[extraEnded].(string)         // "" when absent
	number, _ := extra[extraEndedCase].(float64) // JSON's number; 0 when absent
	delete(extra, extraEnded)
	delete(extra, extraEndedCase)
	return End{How: how, Case: int(number)}
}

// Close records how the temporary ban of case caseID ended, and returns the case; false when the
// case isn't an open temporary ban, which changes nothing. Once q's transaction commits, the
// caller brings the case's post up to date (RefreshPost).
func (s *Service) Close(ctx context.Context, q db.DBTX, caseID int64, end End) (Case, bool, error) {
	extra := map[string]any{extraEnded: end.How}
	if end.Case != 0 {
		extra[extraEndedCase] = end.Case
	}
	ended, err := json.Marshal(extra)
	if err != nil {
		return Case{}, false, fmt.Errorf("encode end of case id %d: %w", caseID, err)
	}
	row, err := queries.New().CloseCase(ctx, q, queries.CloseCaseParams{ID: caseID, Ended: ended})
	return found(row, err, fmt.Sprintf("close case id %d", caseID))
}

// BanSince returns the first ban or softban of the user the bot recorded after since, by the
// database's clock; false if there is none. Bans read from the audit log don't count: Discord
// writes no entry for a ban on a banned user, so such a case is about an earlier ban, recorded late.
func (s *Service) BanSince(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, since time.Time) (Case, bool, error) {
	row, err := queries.New().FirstBanSince(ctx, q, queries.FirstBanSinceParams{
		GuildID: db.ID64(guildID), TargetID: db.ID64(targetID), Since: since,
	})
	return found(row, err, fmt.Sprintf("ban of %d since %s", targetID, since))
}
