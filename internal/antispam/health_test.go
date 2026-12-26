package antispam

import (
	"log/slog"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
)

// TestHealth: the honeypot notice, the detector's posts and the action queue; the mode is the
// host's to report, in Shadow too.
func TestHealth(t *testing.T) {
	t.Parallel()
	tc := clocktest.New(clock())
	report := func(change func(m *Module)) core.Health {
		m := &Module{
			settings: core.Fixed(Settings{}), queue: newActionQueue(tc.Now, actionQueueBytes, nil, nil, slog.New(&logtest.Log{})),
			now: tc.Now, log: slog.New(&logtest.Log{}), recent: newRecent(), dup: NewDetector(DupConfig{Channels: 3, Copies: 5, Window: time.Hour}),
			notice: newNoticeState(),
		}
		change(m)
		return m.Health(t.Context())
	}
	notice := func(out noticeOutcome) core.Health {
		return report(func(m *Module) { m.notice.out = out })
	}
	healthtest.Golden(t, []healthtest.Case{
		{Name: "just started", Health: report(func(*Module) {})},
		{Name: "shadow", Health: report(func(m *Module) {
			m.EnterShadow()
			m.notice.out = noticeOutcome{status: noticeWould, would: wouldPost}
		})},
		{Name: "notice posted", Health: notice(noticeOutcome{status: noticePosted, link: noticeLink(honeypotCh, 1)})},
		{Name: "notice refused", Health: notice(noticeOutcome{status: noticeFailed, reason: msgHealthRefused(refusal(missingPerms()))})},
		{Name: "notice retrying", Health: notice(noticeOutcome{
			status: noticeRetrying, retryAt: tc.Now().Add(time.Minute),
			reason: msgHealthNoAnswer(),
		})},
		{Name: "honeypot gone", Health: notice(noticeOutcome{status: noticeChannelNotFound})},
		{Name: "honeypot is a log channel", Health: notice(noticeOutcome{status: noticeLogChannel})},
		{Name: "everything full", Health: report(func(m *Module) {
			m.dup.order = newRing[postSlot](2)
			for i := range 5 {
				observe(m.dup, snowflake.ID(i+1), 10, snowflake.ID(i+1), time.Duration(i)*time.Second, "text:x")
				m.noteEvictions(t.Context(), m.dup)
			}
			m.noteForgotten(t.Context(), 4)
			for i := range actionQueueSize + 1 {
				m.queue.Enqueue(t.Context(), actionq.Item{Key: snowflake.ID(i + 1), Size: 1 << 10})
			}
		})},
	})
}
