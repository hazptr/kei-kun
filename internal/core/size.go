package core

import (
	"math"

	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// Size is an amount of data in bytes: an argument a message renders through common.size (ADR
// 0007 §7), in bytes under 1 KiB, else in the largest binary unit at most one decimal.
type Size int64

// SizeUnit is the unit a Size is told in.
type SizeUnit uint8

// The units of Size.Scaled, smallest first.
const (
	Bytes SizeUnit = iota
	KiB
	MiB
	GiB
)

// Scaled is s in its unit: bytes under 1 KiB (a negative s too); otherwise the largest unit,
// up to GiB, in which s rounded to a tenth is under 1,024, rounded to a tenth (1048524 bytes
// is 1023.9 KiB, 1048525 bytes 1 MiB).
func (s Size) Scaled() (float64, SizeUnit) {
	if s < 1<<10 {
		return float64(s), Bytes
	}
	v, unit := float64(s), Bytes
	for unit < GiB {
		v /= 1 << 10
		unit++
		if r := math.Round(v*10) / 10; r < 1<<10 || unit == GiB {
			return r, unit
		}
	}
	return v, unit
}

// English is s as English writes it, the same rule as the catalog's common.size messages with
// English's digits and units: "512 B", "1,023 B", "2.4 KiB", "19 MiB" (a whole number drops
// ".0"). Msg.English renders a Size argument with it.
func (s Size) English() string {
	v, unit := s.Scaled()
	pattern := [...]string{Bytes: "{n, number} B", KiB: "{n, number} KiB", MiB: "{n, number} MiB", GiB: "{n, number} GiB"}[unit]
	m, err := msgfmt.Parse(pattern)
	if err != nil {
		return pattern
	}
	return msgfmt.FormatEnglish(m, []msgfmt.Arg{{Name: "n", Value: v}})
}

// String is English: a Size printed by fmt reads as English writes it.
func (s Size) String() string { return s.English() }
