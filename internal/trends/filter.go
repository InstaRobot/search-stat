package trends

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"github.com/InstaRobot/search-stat/internal/wordstat"
)

//go:embed lexicon.json
var lexiconJSON []byte

// Fold only RSS comparison keys. Preserve original titles, matched
// terms and actual Wordstat queries, including their alphabet and accents.
var serbian = strings.NewReplacer(
	"а", "a", "б", "b", "в", "v", "г", "g", "д", "d", "ђ", "dj", "е", "e", "ж", "z", "з", "z", "и", "i",
	"ј", "j", "к", "k", "л", "l", "љ", "lj", "м", "m", "н", "n", "њ", "nj", "о", "o", "п", "p", "р", "r",
	"с", "s", "т", "t", "ћ", "c", "у", "u", "ф", "f", "х", "h", "ц", "c", "ч", "c", "џ", "dz", "ш", "s",
	"đ", "dj", "ž", "z", "ć", "c", "č", "c", "š", "s",
)

var dictionaries = loadDictionaries()

func normalize(lang, word string) string {
	word = strings.ToLower(word)
	if lang == "sr" {
		return serbian.Replace(word)
	}
	return word
}

func loadDictionaries() map[string]map[string]string {
	var groups map[string][][]string
	if err := json.Unmarshal(lexiconJSON, &groups); err != nil {
		panic(err)
	}
	result := make(map[string]map[string]string)
	for lang, classes := range groups {
		forms := make(map[string]string)
		for _, class := range classes {
			for _, word := range class {
				forms[normalize(lang, word)] = normalize(lang, class[0])
			}
		}
		result[lang] = forms
	}
	return result
}

type term struct {
	text  string
	words []string
}

// Filter holds the terms of one invocation. Only the embedded forms are shared.
type Filter struct {
	language         string
	forms            map[string]string
	include, exclude []term
	literal          []string
}

func NewFilter(language string, seeds, include, exclude []string) Filter {
	f := Filter{language: language, forms: dictionaries[language]}
	f.include = f.phrases(include)
	f.exclude = f.phrases(exclude)
	const ruStop = "в во и на для по из от с со как где что это когда к за о об у до под или при не без ли а но про зачем почему"
	const srStop = "u i za na iz do od sa s po o ili da je su kako gde gdje sta što kada kao li ne a у и за на из до од са с по о или да је су како где гдје шта што када као ли не а"
	var stop []string
	switch language {
	case "ru":
		stop = strings.Fields(ruStop)
	case "sr":
		stop = strings.Fields(srStop)
	default:
		// Literal matching still skips service words from both seed lists.
		stop = strings.Fields(ruStop + " " + srStop)
	}
	// Explicit include terms may be numeric. A year in a seed alone
	// is not evidence that an RSS headline is related.
	topical := func(word string) bool {
		return strings.ContainsFunc(word, unicode.IsLetter) && !slices.Contains(stop, strings.ToLower(word))
	}
	for _, seed := range seeds {
		for _, word := range tokens(seed) {
			if topical(word) {
				f.include = append(f.include, term{word, []string{f.key(word)}})
			}
		}
	}
	seen := make(map[string]bool)
	for _, text := range slices.Concat(include, exclude, seeds) {
		for _, word := range tokens(text) {
			key := normalize(language, word)
			if _, known := f.forms[key]; !known && !seen[key] && topical(word) {
				seen[key] = true
				f.literal = append(f.literal, word)
			}
		}
	}
	return f
}

func tokens(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func (f Filter) key(word string) string {
	word = normalize(f.language, word)
	if base, ok := f.forms[word]; ok {
		return base
	}
	return word
}

func (f Filter) words(text string) []string {
	words := tokens(text)
	for i, word := range words {
		words[i] = f.key(word)
	}
	return words
}

func (f Filter) phrases(texts []string) []term {
	var terms []term
	for _, text := range texts {
		if words := f.words(text); len(words) > 0 {
			terms = append(terms, term{text, words})
		}
	}
	return terms
}

// Literal lists the words missing from the dictionary of the language. They
// match a title only as written, so other forms can go unnoticed.
func (f Filter) Literal() []string { return f.literal }

// Match returns the first matching include phrase or seed word, or an empty
// string if the title is excluded, unrelated or unsuitable for a broad query.
func (f Filter) Match(title string) string {
	if _, issue := wordstat.Expression(title, "broad", ""); issue != nil {
		return ""
	}
	words := f.words(title)
	if firstMatch(words, f.exclude) != "" {
		return ""
	}
	return firstMatch(words, f.include)
}

func firstMatch(words []string, terms []term) string {
	for _, t := range terms {
		for i := 0; i+len(t.words) <= len(words); i++ {
			if slices.Equal(words[i:i+len(t.words)], t.words) {
				return t.text
			}
		}
	}
	return ""
}
