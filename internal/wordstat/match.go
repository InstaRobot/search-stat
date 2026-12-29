package wordstat

import (
	"strings"
	"unicode/utf8"

	"github.com/InstaRobot/search-stat/internal/model"
)

// Expression validates the match before any provider call. An empty period
// denotes a request without history granularity, such as a region breakdown.
func Expression(input, match, period string) (string, *model.Issue) {
	invalid := func(code model.Code, message string) (string, *model.Issue) {
		return "", &model.Issue{Source: model.Service, Code: code, Message: message}
	}
	if strings.TrimSpace(input) == "" || utf8.RuneCountInString(input) > 400 {
		return invalid(model.InvalidArgument, "Phrase must contain 1 to 400 characters")
	}
	switch period {
	case "", "rolling_30d", "day", "week", "month":
	default:
		return invalid(model.InvalidArgument, "Unknown Wordstat period")
	}

	words := strings.Fields(input)
	nonPlus := hasNonPlusOperator(words)
	if match != "raw" && (strings.Contains(input, "+") || nonPlus) {
		return invalid(model.UnsupportedMatch, "Wordstat operators require raw mode")
	}
	if period == "week" || period == "month" {
		if match == "phrase" || match == "exact" || nonPlus {
			return invalid(model.UnsupportedMatch, "Weekly and monthly history only support the + operator")
		}
	}

	var expr string
	switch match {
	case "raw":
		expr = strings.TrimSpace(input)
	case "broad":
		expr = strings.Join(words, " ")
	case "phrase":
		expr = `"` + strings.Join(words, " ") + `"`
	case "exact":
		expr = `"[!` + strings.Join(words, " !") + `]"`
	default:
		return invalid(model.UnsupportedMatch, "Unknown Wordstat match mode")
	}
	if utf8.RuneCountInString(expr) > 400 {
		return invalid(model.InvalidArgument, "Wordstat expression exceeds 400 characters")
	}
	return expr, nil
}

// A leading minus excludes a word. A hyphen inside a word is literal.
func hasNonPlusOperator(words []string) bool {
	for _, word := range words {
		if strings.HasPrefix(word, "-") || strings.ContainsAny(word, `"![]()|`) {
			return true
		}
	}
	return false
}
