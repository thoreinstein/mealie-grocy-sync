package poll

import "testing"

func TestNoteReason(t *testing.T) {
	for note, want := range map[string]string{
		"":                                      "",
		"Made as written. Everyone liked it.":   "",
		"Rated 21 out of 10.":                   "",
		"Took it out of the oven at 18:00.":     "",
		"Baked in an 8x8 pan, then a 13x9 pan.": "",
		"Served with a double-crust pie and subtle spice.": "",

		"Shallot instead of onion.":           substitution,
		"Bourbon in place of rum.":            substitution,
		"Sub yogurt for sour cream.":          substitution,
		"Subbed yogurt.":                      substitution,
		"Substituted yogurt.":                 substitution,
		"Swapped the cheddar for Colby.":      substitution,
		"We were out of buttermilk.":          substitution,
		"Used red potatoes.":                  substitution,
		"Tortillas dropped for bowls.":        substitution,
		"Made with thighs.":                   substitution,
		"No lime on hand.":                    substitution,
		"Skipped the lime.":                   substitution,
		"Left out the pork.":                  substitution,
		"Forgot the chocolate chips.":         substitution,
		"Short on soy sauce.":                 substitution,
		"Rated 5 out of 5, but out of limes.": substitution,

		"Roast scaled up to 1.3x.":  scaling,
		"First 1½× batch.":          scaling,
		"Made 2x, for guests.":      scaling,
		"Doubled into two pans.":    scaling,
		"Triple batch for a party.": scaling,
		"Half the recipe.":          scaling,
		"Two batches for nine.":     scaling,

		"Doubled, with milk instead of cream.": substitution,
	} {
		if got := noteReason(note); got != want {
			t.Errorf("%q: reason = %q, want %q", note, got, want)
		}
	}
}
