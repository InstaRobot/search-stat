package trends

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/wordstat"
)

//go:embed lexicon.json
var lexiconJSON []byte

var dictionaries = loadDictionaries()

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
				forms[word] = class[0]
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
	forms            map[string]string
	include, exclude []term
}

func NewFilter(language string, seeds, include, exclude []string) Filter {
	f := Filter{forms: dictionaries[language]}
	f.include = f.phrases(include)
	f.exclude = f.phrases(exclude)
	const ruStop = "в и на для по из от с как"
	const srStop = "u i za na iz у и за на из"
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
	for _, seed := range seeds {
		for _, word := range tokens(seed) {
			if !slices.Contains(stop, strings.ToLower(word)) {
				f.include = append(f.include, term{word, []string{f.key(word)}})
			}
		}
	}
	return f
}

func tokens(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func (f Filter) key(word string) string {
	word = strings.ToLower(word)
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

func (f Filter) Warning() model.Code {
	if f.forms == nil {
		return model.LiteralOnly
	}
	return ""
}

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
