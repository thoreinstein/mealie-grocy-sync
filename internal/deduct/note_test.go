package deduct

import "testing"

func TestSwapMatters(t *testing.T) {
	tracked := []string{"unsalted butter", "eggs", "cherry tomatoes"}
	untracked := []string{"dark rum", "table salt", "purple potatoes"}
	for note, want := range map[string]bool{
		"Bourbon in place of the rum.":              false,
		"Used red potatoes.":                        false,
		"Used a red potato.":                        false,
		"Margarine instead of butter.":              true,
		"Bourbon instead of rum, and only one egg.": true,
		"Used a cherry.":                            true,
		"Used cherries.":                            true,
		"Used what we had.":                         true,
		"Dark chocolate instead.":                   true,
	} {
		if got := swapMatters(note, tracked, untracked); got != want {
			t.Errorf("%q: got %v, want %v", note, got, want)
		}
	}
	if swapMatters("Used what we had.", nil, untracked) {
		t.Error("a swap matters in a recipe without tracked foods")
	}
}
