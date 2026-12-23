package levels

import "sort"

// The curve (ADR 0015 §3): code, not a setting, since changing it would move every member's
// level.
const (
	// MaxXP caps a member's XP everywhere it is written (the flush, staff's changes and the import),
	// so Level is total and every value fits int64 arithmetic with room.
	MaxXP int64 = 1_000_000_000
	// MaxLevel is Level(MaxXP): Cum(838) = 996,664,825 ≤ MaxXP < Cum(839).
	MaxLevel = 838
)

// Need is the XP to go from level l to l + 1: 5l² + 50l + 100.
func Need(l int) int64 {
	n := int64(l)
	return 5*n*n + 50*n + 100
}

// Cum is the total XP of level l, the sum of Need(k) for k < l: Cum(0) = 0, Cum(1) = 100,
// Cum(2) = 255.
func Cum(l int) int64 {
	n := int64(l)
	return 5*(n-1)*n*(2*n-1)/6 + 25*n*(n-1) + 100*n
}

// Level is the largest level l in 0…MaxLevel with Cum(l) ≤ xp; xp below 0 is level 0, above
// MaxXP level MaxLevel.
func Level(xp int64) int {
	xp = min(max(xp, 0), MaxXP)
	// The first level whose total passes xp, less one.
	return sort.Search(MaxLevel+1, func(l int) bool { return Cum(l) > xp }) - 1
}
