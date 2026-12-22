// Package duration reads and writes the bot's duration text: Go's syntax plus d (days) and w
// (weeks). Settings store it, the CLI and the dashboard read and print it, environment seeds
// and messages use it. A leaf package: it imports only the standard library.
package duration

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Day and Week are the units Parse adds to Go's.
const (
	Day  = 24 * time.Hour
	Week = 7 * Day
)

// The limits on moderation durations, shared by every feature that sets them.
const (
	// MaxTimeout is the longest timeout the bot sets: a minute under Discord's 28 days, so a
	// clock running a little ahead of Discord's doesn't get it refused.
	MaxTimeout = 28*Day - time.Minute
	// MaxBanDelete is the longest message history Discord deletes with a ban.
	MaxBanDelete = 7 * Day
	// MinTempban and MaxTempban bound a temporary ban, which the bot ends itself.
	MinTempban = time.Minute
	MaxTempban = 365 * Day
)

// Parse reads a duration: Go's syntax (time.ParseDuration: "90s", "1h30m", "1.5h"), plus d
// (24h) and w (7d) in any combination ("1w2d", "1d12h", "1.5d"). A text without d or w is
// read by time.ParseDuration itself, so it means exactly what it means to Go. A fraction of d or
// w is read as hours, truncated to whole nanoseconds per hour, then multiplied by 24 or 168: it
// can come out up to 167ns short ("0.1d" is exact; a fraction finer than a nanosecond per hour
// isn't).
func Parse(s string) (time.Duration, error) {
	if !strings.ContainsAny(s, "dw") {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return d, nil
	}
	d, ok := parse(s)
	if !ok {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return d, nil
}

// parse reads a text with d or w units: an optional sign, then components.
func parse(s string) (time.Duration, bool) {
	rest, neg := strings.CutPrefix(s, "-")
	if !neg {
		rest = strings.TrimPrefix(rest, "+")
	}
	if rest == "" {
		return 0, false
	}
	// The sum in uint64, so a negative duration reaches math.MinInt64 as Go's does.
	limit := uint64(math.MaxInt64)
	if neg {
		limit++
	}
	var total uint64
	for rest != "" {
		number, unit, tail, ok := nextComponent(rest)
		if !ok {
			return 0, false
		}
		d, ok := componentValue(number, unit)
		if !ok || total > limit-d {
			return 0, false
		}
		total += d
		rest = tail
	}
	if neg {
		return time.Duration(-total), true //nolint:gosec // two's complement: -2^63 is math.MinInt64
	}
	return time.Duration(total), true
}

// nextComponent splits s into its first "<number><unit>" (number as written, with its fraction)
// and the rest.
func nextComponent(s string) (number, unit, rest string, ok bool) {
	i := strings.IndexFunc(s, func(c rune) bool { return (c < '0' || c > '9') && c != '.' })
	if i <= 0 {
		return "", "", "", false
	}
	number, s = s[:i], s[i:]
	j := strings.IndexFunc(s, func(c rune) bool { return (c >= '0' && c <= '9') || c == '.' })
	if j < 0 {
		j = len(s)
	}
	return number, s[:j], s[j:], s[:j] != ""
}

// componentValue is one component, at most math.MaxInt64: d and w as that many hours times 24
// or 168, the rest as time.ParseDuration reads them.
func componentValue(number, unit string) (uint64, bool) {
	mul := time.Duration(1)
	switch unit {
	case "d":
		unit, mul = "h", 24
	case "w":
		unit, mul = "h", 7*24
	default:
	}
	d, err := time.ParseDuration(number + unit)
	if err != nil || d < 0 || d > math.MaxInt64/mul {
		return 0, false
	}
	return uint64(d * mul), true //nolint:gosec // 0 <= d*mul <= math.MaxInt64, checked above
}

// Format is d as Parse reads it back exactly, in whole units, largest first, each part below
// the next unit: "1d", "1h30m", "27d23h59m", "1s500ms". Days become weeks only when they are
// whole weeks ("1w", "2w12h"; "9d" stays); zero is "0".
func Format(d time.Duration) string {
	if d == 0 {
		return "0"
	}
	var b strings.Builder
	n := uint64(d) //nolint:gosec // two's complement: negated below for a negative d
	if d < 0 {
		b.WriteByte('-')
		n = -n
	}
	units := [...]struct {
		name string
		size uint64
	}{
		{"d", uint64(Day)},
		{"h", uint64(time.Hour)},
		{"m", uint64(time.Minute)},
		{"s", uint64(time.Second)},
		{"ms", uint64(time.Millisecond)},
		{"us", uint64(time.Microsecond)},
		{"ns", uint64(time.Nanosecond)},
	}
	for _, u := range units {
		q := n / u.size
		n %= u.size
		switch {
		case q == 0:
		case u.name == "d" && q%7 == 0:
			b.WriteString(strconv.FormatUint(q/7, 10) + "w")
		default:
			b.WriteString(strconv.FormatUint(q, 10) + u.name)
		}
	}
	return b.String()
}

// Unit is a unit a duration is told in, in prose: days down to milliseconds.
type Unit uint8

// The units of Parts, largest first.
const (
	Days Unit = iota
	Hours
	Minutes
	Seconds
	Milliseconds
)

// Part is a whole number of one unit.
type Part struct {
	Unit Unit
	N    int64
}

// Parts is d in its two largest non-zero units, largest first, each below the next unit and
// the rest truncated: "1d 5m" for 1d0h5m30s, "23h 59m" for 23h59m59s, "12s" for 12.345s, "1h"
// for 1h0m0s5ms. Milliseconds only for d under a second: "999ms" for 999.9ms. Days stay days
// (no weeks). Nil for d under a millisecond, zero or negative.
func Parts(d time.Duration) []Part {
	if d < time.Second {
		if d < time.Millisecond {
			return nil
		}
		return []Part{{Unit: Milliseconds, N: int64(d / time.Millisecond)}}
	}
	sizes := [...]time.Duration{Day, time.Hour, time.Minute, time.Second}
	var out []Part
	for i, size := range sizes {
		if d < size {
			continue
		}
		out = append(out, Part{Unit: Unit(i), N: int64(d / size)})
		d %= size
		if len(out) == 2 {
			break
		}
	}
	return out
}
