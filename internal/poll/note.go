package poll

import "regexp"

// Reasons a cook goes to the review queue.
const (
	automaticOnly = "automatic_only"
	// Substitution is for a swap that may change what to deduct.
	Substitution = "substitution_note"
	scaling      = "scaling_note"
)

var (
	// Not about ingredients: ratings, and food coming out of the oven.
	harmless = regexp.MustCompile(`(?i)\d+ out of \d+|\bout of the\b`)

	substitutionWords = regexp.MustCompile(`(?i)\b(` +
		`instead|in place of|sub|subs|subbed|subbing|substitut\w*|swap\w*|` +
		`out of|short on|on hand|used|dropped|made with|` +
		`skipped|omitted|left out|forgot)\b`)

	scalingWords = regexp.MustCompile(`(?i)\b(` +
		`scal(e|ed|ing)|doubled|tripled|quadrupled|halved|` +
		`(half|double|triple)( a| the)? (batch|recipe)|` +
		`(two|three|four|\d+) batches)\b` +
		`|[\d¼½¾⅓⅔]\s?[x×]([^\pL\d]|$)`)
)

// noteReason says why a cook note may need review, or returns "" when it
// mentions no change of ingredients or batch size. It would rather send a
// harmless note to review than miss a change.
func noteReason(note string) string {
	note = harmless.ReplaceAllString(note, "")
	switch {
	case scalingWords.MatchString(note):
		return scaling
	case substitutionWords.MatchString(note):
		return Substitution
	}
	return ""
}
