package wordstat

import (
	"strings"
	"testing"

	"github.com/InstaRobot/search-stat/internal/model"
)

func TestExpression(t *testing.T) {
	for _, tc := range []struct{ input, match, period, want string }{
		{"  мобильный\u00a0 Интернет ", "broad", "month", "мобильный Интернет"},
		{"сим-карта", "broad", "week", "сим-карта"},
		{"  связь\tв Сербии ", "phrase", "day", `"связь в Сербии"`},
		{"мобильный интернет", "exact", "rolling_30d", `"[!мобильный !интернет]"`},
		{"связь  в Сербии", "exact", "day", `"[!связь !в !Сербии]"`},
		{"  [!связь  +в Сербии] -роуминг ", "raw", "day", "[!связь  +в Сербии] -роуминг"},
		{"(сим|esim)", "raw", "", "(сим|esim)"},
		{"связь +в Сербии +и РФ", "raw", "week", "связь +в Сербии +и РФ"},
		{"интернет +в Москве", "raw", "month", "интернет +в Москве"},
	} {
		got, issue := Expression(tc.input, tc.match, tc.period)
		if issue != nil || got != tc.want {
			t.Errorf("%+v: got %q, %v", tc, got, issue)
		}
	}
}

func TestExpressionRestrictions(t *testing.T) {
	reject := func(input, match, period string, code model.Code) {
		t.Helper()
		got, issue := Expression(input, match, period)
		if got != "" || issue == nil || issue.Code != code || issue.Retryable {
			t.Errorf("%q/%s/%s: got %q, %#v, want %s", input, match, period, got, issue, code)
		}
	}
	for _, period := range []string{"week", "month"} {
		for _, match := range []string{"phrase", "exact"} {
			reject("связь", match, period, model.UnsupportedMatch)
		}
		for _, input := range []string{`"связь"`, "связь -роуминг", "[связь]", "!связь", "(сим|esim)", "a|b"} {
			reject(input, "raw", period, model.UnsupportedMatch)
		}
	}
	for _, match := range []string{"broad", "phrase", "exact"} {
		for _, op := range `"+-![]()|` {
			reject("связь "+string(op)+"слово", match, "day", model.UnsupportedMatch)
		}
	}
	reject(" \u00a0 ", "raw", "day", model.InvalidArgument)
	reject("слово", "unknown", "day", model.UnsupportedMatch)
	reject("слово", "raw", "year", model.InvalidArgument)
}

func TestExpressionLength(t *testing.T) {
	for match, size := range map[string]int{"broad": 400, "raw": 400, "phrase": 398, "exact": 395} {
		input := strings.Repeat("ё", size)
		if _, issue := Expression(input, match, "day"); issue != nil {
			t.Errorf("%s at limit: %v", match, issue)
		}
		if got, issue := Expression(input+"ё", match, "day"); got != "" || issue == nil || issue.Code != model.InvalidArgument {
			t.Errorf("%s over limit: %#v", match, issue)
		}
	}
}
