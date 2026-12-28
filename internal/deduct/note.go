package deduct

import (
	"slices"
	"strings"
	"unicode"
)

// swapMatters reports whether a note about a swap can change what a cook takes
// from Grocy, given the names of the recipe's tracked and untracked foods. A
// note that names none of the recipe's foods might, so it does.
func swapMatters(note string, tracked, untracked []string) bool {
	if len(tracked) == 0 {
		return false
	}
	named := words(note)
	for _, name := range tracked {
		for _, word := range words(name) {
			if len(word) > 2 && slices.Contains(named, word) {
				return true
			}
		}
	}
	for _, name := range untracked {
		// The last word is the food itself, as in "kosher salt".
		if food := words(name); len(food) > 0 && slices.Contains(named, food[len(food)-1]) {
			return false
		}
	}
	return true
}

// words splits text into lower case words without their plural endings.
func words(text string) []string {
	all := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) })
	for i, word := range all {
		word = strings.TrimSuffix(strings.TrimSuffix(word, "s"), "e")
		if stem, ok := strings.CutSuffix(word, "y"); ok {
			word = stem + "i"
		}
		all[i] = word
	}
	return all
}
