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

		"Shallot instead of onion.":           Substitution,
		"Bourbon in place of rum.":            Substitution,
		"Sub yogurt for sour cream.":          Substitution,
		"Subbed yogurt.":                      Substitution,
		"Substituted yogurt.":                 Substitution,
		"Swapped the cheddar for Colby.":      Substitution,
		"We were out of buttermilk.":          Substitution,
		"Used red potatoes.":                  Substitution,
		"Tortillas dropped for bowls.":        Substitution,
		"Made with thighs.":                   Substitution,
		"No lime on hand.":                    Substitution,
		"Skipped the lime.":                   Substitution,
		"Left out the pork.":                  Substitution,
		"Forgot the chocolate chips.":         Substitution,
		"Short on soy sauce.":                 Substitution,
		"Rated 5 out of 5, but out of limes.": Substitution,

		"Roast scaled up to 1.3x.":  scaling,
		"First 1½× batch.":          scaling,
		"Made 2x, for guests.":      scaling,
		"Doubled into two pans.":    scaling,
		"Triple batch for a party.": scaling,
		"Half the recipe.":          scaling,
		"Two batches for nine.":     scaling,

		"Doubled, with milk instead of cream.": scaling,
	} {
		if got := noteReason(note); got != want {
			t.Errorf("%q: reason = %q, want %q", note, got, want)
		}
	}
}
