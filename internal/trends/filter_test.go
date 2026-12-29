package trends

import (
	"testing"

	"github.com/InstaRobot/search-stat/internal/model"
)

func TestFilterPhrases(t *testing.T) {
	f := NewFilter("ru", nil, []string{"мобильная связь", "..."}, []string{"вакансия", "без оплаты"})
	for title, want := range map[string]string{
		"мобильной связи":               "мобильная связь",
		"вакансии в мобильной связи":    "",
		"О МОБИЛЬНОЙ—СВЯЗИ без доплаты": "мобильная связь",
		"мобильную связь без оплаты":    "",
		"мобильная новая связь":         "",
		"связь мобильная":               "",
		"автомобильная связь":           "",
		"мобильная связь2":              "",
		"мобильная мобильном связью":    "мобильная связь",
		"прочее": "",
	} {
		if got := f.Match(title); got != want {
			t.Errorf("%q matched %q, want %q", title, got, want)
		}
	}
}

func TestFilterPerCall(t *testing.T) {
	first := NewFilter("ru", []string{"интернет в турции"}, []string{"мобильный интернет"}, []string{"вакансия"})
	second := NewFilter("ru", nil, []string{"вакансия"}, nil)
	for _, tc := range []struct{ title, a, b string }{
		{"мобильного интернета", "мобильный интернет", ""},
		{"вакансии в интернете", "", "вакансия"},
		{"в Турции", "турции", ""},
		{"в", "", ""},
	} {
		if a, b := first.Match(tc.title), second.Match(tc.title); a != tc.a || b != tc.b {
			t.Errorf("%q matched (%q, %q), want (%q, %q)", tc.title, a, b, tc.a, tc.b)
		}
	}
}

func TestFilterLanguages(t *testing.T) {
	for _, tc := range []struct {
		lang, term, title string
		match             bool
	}{
		{"sr", "mobilni internet", "Mobilne internetom", true},
		{"sr", "мобилна интернет", "мобилног интернету", true},
		{"sr", "mobilna", "мобилна", false},
		{"sr", "интернет", "интернете", false},
		{"ru", "интернет", "интернету", false},
		{"ru", "ёлка", "елка", false},
		{"sr", "čaj", "caj", false},
		{"en", "связь", "связи", false},
		{"en", "5G", "новости 5g", true},
		{"", "интернет", "интернета", false},
		{"", "5G", "15G", false},
	} {
		f := NewFilter(tc.lang, []string{tc.term}, nil, nil)
		if got := f.Match(tc.title); (got != "") != tc.match {
			t.Errorf("%+v matched %q", tc, got)
		}
		var warning model.Code
		if tc.lang == "en" || tc.lang == "" {
			warning = model.LiteralOnly
		}
		if got := f.Warning(); got != warning {
			t.Errorf("%s warning %q want %q", tc.lang, got, warning)
		}
	}
}

func TestFilterSeedAndOperators(t *testing.T) {
	f := NewFilter("sr", []string{"u i za na iz у и за на из mobilni"}, []string{"za nas"}, []string{"posao"})
	for _, title := range []string{"u", "из", "za", "posao mobilna", "+mobilni", "mobilni -posao2", "[mobilni]", ""} {
		if got := f.Match(title); got != "" {
			t.Errorf("%q matched %q", title, got)
		}
	}
	if f.Match("za nas") != "za nas" || f.Match("mobilne") != "mobilni" {
		t.Error("expected phrase and individual seed matches")
	}
	if NewFilter("", []string{"fast internet"}, nil, nil).Match("internet") != "internet" {
		t.Error("missing literal seed match")
	}
}

func TestLiteralFilterSkipsSeedStopWords(t *testing.T) {
	for _, lang := range []string{"", "en"} {
		f := NewFilter(lang, []string{"интернет В турции", "put ZA more", "пут У град"}, []string{"за нас"}, nil)
		for title, want := range map[string]string{
			"погода в москве": "",
			"vreme za vikend": "",
			"време у селу":    "",
			"в Турции":        "турции",
			"за нас":          "за нас",
		} {
			if got := f.Match(title); got != want {
				t.Errorf("language %q: %q matched %q, want %q", lang, title, got, want)
			}
		}
	}
}
