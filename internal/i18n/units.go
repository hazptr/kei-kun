package i18n

import (
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

// durationFormat is how a Duration placeholder renders (ADR 0007 §7), its "format" in English's
// metadata: value (duration.Format's syntax, the same in every locale), narrow or long.
type durationFormat string

const (
	formatNarrow durationFormat = "narrow" // common.duration.narrow: "1 h 30 min"
	formatLong   durationFormat = "long"   // common.duration.long: "1 hour 30 minutes"
)

// duration renders d in format: narrow and long as duration.Parts tells it, each part a
// common.duration message of the unit, two joined by common.duration.pair, zero (and d under a
// millisecond, or negative) as 0 seconds; any other format as duration.Format writes it.
func (p *Printer) duration(d time.Duration, format durationFormat) string {
	if format != formatNarrow && format != formatLong {
		return duration.Format(d)
	}
	parts := duration.Parts(d)
	if len(parts) == 0 {
		parts = []duration.Part{{Unit: duration.Seconds}}
	}
	m := unitMsg(parts[0], format)
	if len(parts) == 2 {
		m = MsgDurationPair(m, unitMsg(parts[1], format))
	}
	return p.Text(m)
}

// unitMsg is the common.duration message of one part in format, narrow or long.
func unitMsg(part duration.Part, format durationFormat) core.Msg {
	n := int(part.N)
	if format == formatLong {
		return [...]func(int) core.Msg{
			duration.Days: MsgDurationLongDay, duration.Hours: MsgDurationLongHour,
			duration.Minutes: MsgDurationLongMinute, duration.Seconds: MsgDurationLongSecond,
			duration.Milliseconds: MsgDurationLongMillisecond,
		}[part.Unit](n)
	}
	return [...]func(int) core.Msg{
		duration.Days: MsgDurationNarrowDay, duration.Hours: MsgDurationNarrowHour,
		duration.Minutes: MsgDurationNarrowMinute, duration.Seconds: MsgDurationNarrowSecond,
		duration.Milliseconds: MsgDurationNarrowMillisecond,
	}[part.Unit](n)
}

// sizeMsg is s as its common.size message: in its unit (core.Size.Scaled), a whole number
// without ".0".
func sizeMsg(s core.Size) core.Msg {
	v, unit := s.Scaled()
	return [...]func(float64) core.Msg{
		core.Bytes: MsgSizeByte, core.KiB: MsgSizeKib, core.MiB: MsgSizeMib, core.GiB: MsgSizeGib,
	}[unit](v)
}
