package trends

import (
	"slices"
	"testing"
)

func TestYearAndStopWordsAreNotTopics(t *testing.T) {
	for _, tc := range []struct{ lang, seed, title string }{
		{"ru", "ипотека 2026", "программа передач на 31 декабря 2026"},
		{"ru", "где купить чай", "где поесть"},
		{"sr", "kako kupiti čaj 2026", "Како платити 2026"},
		{"en", "5G 2026", "summer 2026"},
	} {
		if got := NewFilter(tc.lang, []string{tc.seed}, nil, nil).Match(tc.title); got != "" {
			t.Error(tc, got)
		}
	}
	f := NewFilter("ru", []string{"5G 2026"}, []string{"2025"}, nil)
	if f.Match("Связь 5g") != "5G" || f.Match("Итоги 2025") != "2025" {
		t.Error("explicit term or mixed alphanumeric token lost")
	}
}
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
		{"sr", "mobilna", "мобилна", true},
		{"sr", "интернет", "интернете", false},
		{"ru", "интернет", "интернету", true},
		{"ru", "ёлка", "елка", false},
		{"sr", "čaj", "caj", true},
		{"en", "связь", "связи", false},
		{"en", "5G", "новости 5g", true},
		{"", "интернет", "интернета", false},
		{"", "5G", "15G", false},
	} {
		f := NewFilter(tc.lang, []string{tc.term}, nil, nil)
		if got := f.Match(tc.title); (got != "") != tc.match {
			t.Errorf("%+v matched %q", tc, got)
		}
	}
}

func TestLiteralWords(t *testing.T) {
	for _, tc := range []struct {
		lang                   string
		seeds, include, except []string
		want                   []string
	}{
		{"ru", []string{"интернет в Турции 2026"}, []string{"роуминг"}, []string{"вакансии"}, nil},
		{"ru", []string{"ипотека для Самозанятых", "ИПОТЕКА 2026"}, []string{"ставки по ипотеке"}, []string{"вклад"}, []string{"ставки", "ипотеке", "вклад", "ипотека", "Самозанятых"}},
		{"sr", []string{"Мобилни internet za čaj"}, nil, nil, []string{"čaj"}},
		{"en", []string{"5G roaming for 2026"}, nil, nil, []string{"5G", "roaming", "for"}},
		{"", []string{"интернет в турции"}, nil, nil, []string{"интернет", "турции"}},
	} {
		if got := NewFilter(tc.lang, tc.seeds, tc.include, tc.except).Literal(); !slices.Equal(got, tc.want) {
			t.Errorf("%q %v: %q, want %q", tc.lang, tc.seeds, got, tc.want)
		}
	}
}

func TestTravelTrendFilter(t *testing.T) {
	ru := NewFilter("ru", []string{"интернет в турции"}, []string{"роуминг", "мобильный"}, []string{"вакансия"})
	for title, want := range map[string]string{"Турция": "турции", "о роуминге": "роуминг", "мобильных": "мобильный", "мобильное": "мобильный", "мобильным": "мобильный", "вакансия в роуминге": ""} {
		if got := ru.Match(title); got != want {
			t.Errorf("%s => %s", title, got)
		}
	}
	sr := NewFilter("sr", nil, []string{"mobilni internet", "Niš", "Đorđe", "ljubav", "putovanje"}, []string{"posao"})
	for title, want := range map[string]string{"Мобилног интернета": "mobilni internet", "Ниш": "Niš", "Nis": "Niš", "Ђорђе": "Đorđe", "Djordje": "Đorđe", "Љубав": "ljubav", "путовања": "putovanje", "посао у нишу": "", "послови mobilni internet": "", "ниша": ""} {
		if got := sr.Match(title); got != want {
			t.Errorf("%s => %s", title, got)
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
