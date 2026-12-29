package model

import (
	"encoding/json"
	"testing"
)

func TestCandidateEvidence(t *testing.T) {
	var set Candidates
	scope := Scope{Market: "RS", Device: "all", Match: "broad", Period: "rolling_30d"}
	rss := Origin{Kind: RSS, MatchedTerm: new("veza"), ApproxTraffic: new("500+")}
	first := set.Add(scope, "  Mobilna\u00a0 VEZA ", 2, rss)
	second := set.Add(scope, "druga", 1, Origin{Kind: Seed})
	result := Origin{Kind: Results, Parent: new("telefon"), Count: new(int64(0))}
	got := set.Add(scope, "mobilna veza", 1, result)
	if got != first || got.Phrase != "Mobilna VEZA" || got.Depth != 1 || len(set.Items) != 2 || set.Items[0] != first || first.ID == second.ID || first.ID == "" {
		t.Fatalf("unstable candidate: %+v", got)
	}
	if len(got.Origins) != 2 || got.Origins[0] != rss || got.Origins[1] != result || got.Count30D == nil || *got.Count30D != 0 {
		t.Fatalf("lost evidence: %+v", got)
	}
	var other Candidates
	fresh := other.Add(scope, "mobilna veza", 0, rss)
	if fresh.ID != first.ID || fresh.Count30D != nil || len(fresh.Origins) != 1 {
		t.Fatal("state leaked between calls")
	}
}

func TestOriginIdentityAndConflict(t *testing.T) {
	var set Candidates
	add := func(kind OriginKind, parent string, n int64) *Candidate {
		return set.Add(Scope{}, "тема", 0, Origin{Kind: kind, Parent: new(parent), Count: new(n)})
	}
	add(Associations, "a", 99)
	add(Results, "a", 0)
	add(Results, "a", 0)
	add(Results, "b", 0)
	add(Associations, "b", 0)
	add(Results, "b", 7)
	add(Results, "b", 3)
	c := add(Associations, "c", 100)
	if len(c.Origins) != 7 || c.CountKind != Results || c.Count30D == nil || *c.Count30D != 7 || c.CountReason != ConflictingCount {
		t.Fatalf("conflict: %+v", c)
	}
}

func TestRequestKeys(t *testing.T) {
	base := Scope{Market: "RU", Device: "phone", Match: "broad", Period: "month"}
	key := func(s Scope, p string) RequestKey { return RequestKey{CandidateKey: s.Key(p), Method: "GetDynamics"} }
	want := key(base, "ёлка")
	if key(base, " ЁЛКА ") != want {
		t.Fatal("case or whitespace")
	}
	for _, p := range []string{"елка", "ёлк\u0061", "ёлка́", "!ёлка"} {
		if key(base, p) == want {
			t.Errorf("merged %q", p)
		}
	}
	for _, s := range []Scope{{"RS", "phone", "broad", "month"}, {"RU", "all", "broad", "month"}, {"RU", "phone", "exact", "month"}, {"RU", "phone", "broad", "day"}} {
		if key(s, "ёлка") == want {
			t.Errorf("merged scope %+v", s)
		}
	}
	base.Match = "raw"
	if key(base, `"два  слова"`) == key(base, `"два слова"`) {
		t.Fatal("raw spacing lost")
	}
}

func TestNullableFields(t *testing.T) {
	p := Point{Date: "2026-01-01", Count: new(int64(0))}
	b, err := json.Marshal(p)
	if err != nil || string(b) != `{"date":"2026-01-01","count":0,"share":null}` {
		t.Fatalf("%s %v", b, err)
	}
	issue := Issue{Code: InvalidProviderData, Source: Wordstat, Index: new(0), Message: "invalid count"}
	var round Issue
	b, err = json.Marshal(issue)
	if err != nil || json.Unmarshal(b, &round) != nil || round.Index == nil || *round.Index != 0 || round.Error() != "invalid count" || round.Code != InvalidProviderData {
		t.Fatalf("%s %v", b, err)
	}
}
