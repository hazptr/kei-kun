package extmatch

import "testing"

func TestBudgetCost(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, key   string
		words, size int
	}{
		{"Abc", "abc", 0, 0},
		{"A B C", "a b c", 0, 0},
		{"Example", "example", 1, 7 + 7},
		{"Example Scans", "example scans", 3, 13 + 13 + 12},
		{"A B C D", "a b c d", 5, 7 + 7 + 4},
		{"Café!", "cafe", 1, 6 + 4},
		{"Reader2.0", "reader2 0", 4, 9 + 10 + 8},
	} {
		key, w, s := NewBudget().Cost(tt.name)
		if key != tt.key || w != tt.words || s != tt.size {
			t.Errorf("Cost(%q) = %q, %d, %d; want %q, %d, %d", tt.name, key, w, s, tt.key, tt.words, tt.size)
		}
	}
}

func TestBudgetCharge(t *testing.T) {
	t.Parallel()
	b := NewBudget()
	if !b.Charge(MaxCatalogWords-1, 10) || b.Charge(2, 0) || !b.Charge(1, 0) || b.Charge(0, MaxCatalogBytes) {
		t.Error("words bound")
	}
	if !b.Charge(0, MaxCatalogBytes-10) || b.Charge(0, 1) {
		t.Error("bytes bound")
	}
}
