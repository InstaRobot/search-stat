package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

const environmentListen = "0.0.0.0:8080"

// Environment mode is for a single agent. Never mix file and environment
// credentials or include their values in startup errors.
func loadEnvironment() (*Config, error) {
	token := os.Getenv("MCP_AUTH_TOKEN")
	if !validToken(token) {
		return nil, errors.New("MCP_AUTH_TOKEN")
	}
	c := &Config{
		Listen:         environmentListen,
		Agents:         []AccessKey{{ID: "default", Key: token}},
		AllowedOrigins: make(map[string]bool),
	}
	for name, dst := range map[string]**int64{
		"DEFAULT_BUDGET_KOPECKS": &c.Limits.Default,
		"MAX_BUDGET_KOPECKS":     &c.Limits.Maximum,
		"DAILY_BUDGET_KOPECKS":   &c.Limits.Daily,
	} {
		if raw, ok := os.LookupEnv(name); ok {
			n, err := strconv.ParseUint(raw, 10, 53)
			if err != nil {
				return nil, errors.New(name)
			}
			*dst = new(int64(n))
		}
	}
	if !validLimits(c.Limits) {
		return nil, errors.New("DEFAULT_BUDGET_KOPECKS")
	}
	if raw := os.Getenv("MCP_ALLOWED_ORIGINS"); raw != "" {
		for origin := range strings.SplitSeq(raw, ",") {
			origin = strings.TrimSpace(origin)
			if !validOrigin(origin) {
				return nil, errors.New("MCP_ALLOWED_ORIGINS")
			}
			c.AllowedOrigins[origin] = true
		}
	}

	markets := make(map[string]bool)
	for code := range strings.SplitSeq(envOr("MARKETS", "RU,RS"), ",") {
		code = strings.TrimSpace(code)
		if !country.MatchString(code) || markets[code] {
			return nil, errors.New("MARKETS")
		}
		markets[code] = true
	}
	switch envOr("GOOGLE_TRENDS_ENABLED", "true") {
	case "true":
		c.GoogleTrendsRSS.Enabled = true
	case "false":
	default:
		return nil, errors.New("GOOGLE_TRENDS_ENABLED")
	}
	c.GoogleTrendsRSS.Markets = markets

	folder, key := os.Getenv("YANDEX_FOLDER_ID"), os.Getenv("YANDEX_API_KEY")
	regions := os.Getenv("YANDEX_REGIONS")
	if folder == "" && key == "" && regions == "" {
		return c, nil
	}
	if folder != "" && !validToken(folder) {
		return nil, errors.New("YANDEX_FOLDER_ID")
	}
	if !validToken(key) || key == token {
		return nil, errors.New("YANDEX_API_KEY")
	}
	// Optional subset for installations serving additional RSS-only countries.
	selected := markets
	if raw, set := os.LookupEnv("YANDEX_MARKETS"); set {
		selected = make(map[string]bool)
		for code := range strings.SplitSeq(raw, ",") {
			code = strings.TrimSpace(code)
			if !markets[code] || selected[code] {
				return nil, errors.New("YANDEX_MARKETS")
			}
			selected[code] = true
		}
	}
	mapping, err := wordstatRegions(selected, regions)
	if err != nil {
		return nil, err
	}
	c.Wordstat = Wordstat{
		Source: Source{Enabled: true}, FolderID: folder, Key: key, Markets: mapping,
	}
	return c, nil
}

func envOr(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func validToken(s string) bool {
	for i := range len(s) {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return s != ""
}

// These are expected IDs, not evidence of Wordstat coverage. NewCall still
// checks both ID and label against GetRegionsTree before any paid request.
// https://yandex.ru/dev/tasks-api/doc/ru/regions
func wordstatRegions(markets map[string]bool, raw string) (map[string]Region, error) {
	defaults := map[string]Region{
		"RU": {ID: "225", Label: "Россия"},
		"RS": {ID: "180", Label: "Сербия"},
	}
	selected := make(map[string]Region)
	if raw != "" {
		if !decodeJSON(strings.NewReader(raw), &selected) || selected == nil {
			return nil, errors.New("YANDEX_REGIONS")
		}
		for code, region := range selected {
			if !markets[code] || !region.valid() {
				return nil, errors.New("YANDEX_REGIONS")
			}
		}
	}
	for code := range markets {
		if _, ok := selected[code]; ok {
			continue
		}
		region, ok := defaults[code]
		if !ok {
			return nil, errors.New("YANDEX_REGIONS")
		}
		selected[code] = region
	}
	return selected, nil
}
