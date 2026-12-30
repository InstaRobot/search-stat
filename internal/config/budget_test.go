package config

import (
	"strings"
	"testing"
)

func TestBudgetConfig(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("DEFAULT_BUDGET_KOPECKS", "2")
	t.Setenv("MAX_BUDGET_KOPECKS", "10")
	t.Setenv("DAILY_BUDGET_KOPECKS", "0")
	for _, file := range []bool{false, true} {
		if file {
			fixture(t, strings.Replace(valid, "{", `{"limits":{"default_budget_kopecks":2,"max_budget_kopecks":10,"daily_budget_kopecks":0},`, 1), "two")
		}
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		p := cfg.Limits
		if *p.Default != 2 || *p.Maximum != 10 || *p.Daily != 0 {
			t.Fatal("budget configuration lost")
		}
	}
	for _, invalid := range []string{`"default_budget_kopecks":-1`, `"max_budget_kopecks":1,"default_budget_kopecks":2`, `"daily_budget_kopecks":9007199254740992`} {
		fixture(t, strings.Replace(valid, "{", `{"limits":{`+invalid+"},", 1), "two")
		assertField(t, "limits")
	}
	for _, val := range []string{"-1", "1.5", "", "9007199254740992"} {
		runtimeEnv(t)
		t.Setenv("MAX_BUDGET_KOPECKS", val)
		assertField(t, "MAX_BUDGET_KOPECKS")
	}
}
