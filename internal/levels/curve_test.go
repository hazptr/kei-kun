package levels

import (
	"math/rand/v2"
	"testing"
)

// TestCurve: the totals of ADR 0015 §3 and Level at each boundary, 0 and the cap.
func TestCurve(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		l   int
		cum int64
	}{{0, 0}, {1, 100}, {2, 255}, {10, 4675}, {100, 1_899_250}, {MaxLevel, 996_664_825}} {
		if got := Cum(c.l); got != c.cum {
			t.Errorf("Cum(%d) = %d, want %d", c.l, got, c.cum)
		}
	}
	if Need(0) != 100 || Need(1) != 155 || Need(10) != 1100 {
		t.Errorf("Need(0, 1, 10) = %d, %d, %d; want 100, 155, 1100", Need(0), Need(1), Need(10))
	}
	if Cum(MaxLevel+1) <= MaxXP {
		t.Errorf("Cum(%d) = %d, want above the cap", MaxLevel+1, Cum(MaxLevel+1))
	}
	for l := 1; l <= MaxLevel; l++ {
		if got := Level(Cum(l) - 1); got != l-1 {
			t.Fatalf("Level(Cum(%d) - 1) = %d, want %d", l, got, l-1)
		}
		if got := Level(Cum(l)); got != l {
			t.Fatalf("Level(Cum(%d)) = %d, want %d", l, got, l)
		}
		if Cum(l+1)-Cum(l) != Need(l) {
			t.Fatalf("Cum(%d) - Cum(%d) = %d, want Need = %d", l+1, l, Cum(l+1)-Cum(l), Need(l))
		}
	}
	for _, c := range []struct {
		xp   int64
		want int
	}{{0, 0}, {-5, 0}, {99, 0}, {MaxXP, MaxLevel}, {MaxXP + 1, MaxLevel}, {1 << 62, MaxLevel}} {
		if got := Level(c.xp); got != c.want {
			t.Errorf("Level(%d) = %d, want %d", c.xp, got, c.want)
		}
	}
}

// TestLevelProperty: Level is monotone and Cum(Level(x)) ≤ x < Cum(Level(x)+1) over [0, cap].
func TestLevelProperty(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	prev, prevLevel := int64(0), 0
	xs := make([]int64, 0, 100_000)
	for range 100_000 {
		xs = append(xs, r.Int64N(MaxXP+1))
	}
	xs = append(xs, 0, MaxXP)
	for _, x := range xs {
		l := Level(x)
		if Cum(l) > x || (l < MaxLevel && x >= Cum(l+1)) {
			t.Fatalf("Level(%d) = %d: Cum = %d, next %d", x, l, Cum(l), Cum(l+1))
		}
		if (x > prev && l < prevLevel) || (x < prev && l > prevLevel) {
			t.Fatalf("Level(%d) = %d against Level(%d) = %d: not monotone", x, l, prev, prevLevel)
		}
		prev, prevLevel = x, l
	}
}
