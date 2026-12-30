package wordstat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type topRecorder struct {
	*recorder
	data    []byte
	failure *provider.Failure
}

func (r *topRecorder) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	data, fail := r.recorder.Wordstat(ctx, l, m, p)
	if m == budget.Top {
		return r.data, r.failure
	}
	return data, fail
}

func topFixture(t *testing.T) (*Call, *topRecorder) {
	t.Helper()
	r, cfg := fixture(t)
	data, err := os.ReadFile("testdata/top.json")
	if err != nil {
		t.Fatal(err)
	}
	client := &topRecorder{recorder: r, data: data}
	return NewCall(t.Context(), client, budget.New(nil, 10), cfg, "RU"), client
}

func TestTopEvidence(t *testing.T) {
	call, r := topFixture(t)
	top, fail := call.GetTop("мобильный интернет", "broad", "phone", 50)
	if fail != nil || *top.TotalCount != 9007199254740991 || len(top.Results) != 1 || len(top.Associations) != 2 {
		t.Fatal(top, fail)
	}
	var req struct {
		FolderID, Phrase, NumPhrases string
		Devices, Regions             []string
	}
	if err := json.Unmarshal([]byte(r.bodies[1]), &req); err != nil || req.FolderID != "demo" || req.Phrase != "мобильный интернет" || req.NumPhrases != "50" || !slices.Equal(req.Devices, []string{"DEVICE_PHONE"}) || !slices.Equal(req.Regions, []string{"123"}) {
		t.Fatal(err, r.bodies)
	}
	var ideas model.Candidates
	top.AddIdeas(&ideas, model.Scope{Market: "RU", Device: "phone", Match: "broad"}, 1)
	if len(ideas.Items) != 2 || *ideas.Items[1].Count30D != 0 {
		t.Fatal(ideas.Items)
	}
	c := ideas.Items[0]
	if c.Phrase != "мобильная связь" || c.Depth != 1 || *c.Count30D != 12 || c.CountKind != model.Results || c.CountReason != model.ConflictingCount || len(c.Origins) != 2 {
		t.Fatal(c)
	}
	for i, o := range c.Origins {
		if *o.Parent != "мобильный интернет" || o.Kind != []model.OriginKind{model.Results, model.Associations}[i] || *o.Count != []int64{12, 35}[i] {
			t.Fatal(o)
		}
	}
}

func TestTopUniquePerCall(t *testing.T) {
	call, r := topFixture(t)
	var wg sync.WaitGroup
	for _, phrase := range []string{"Два слова", " два  слова ", "ДВА СЛОВА"} {
		wg.Go(func() {
			if _, fail := call.GetTop(phrase, "broad", "all", 50); fail != nil {
				t.Error(fail)
			}
		})
	}
	wg.Wait()
	if !slices.Equal(r.methods, []budget.Method{budget.Tree, budget.Top}) {
		t.Fatal(r.methods)
	}
	for _, phrase := range []string{"другая", "другая"} {
		if _, fail := call.GetTop(phrase, "exact", "all", 50); fail != nil {
			t.Fatal(fail)
		}
	}
	var body struct{ Phrase string }
	if len(r.methods) != 3 || json.Unmarshal([]byte(r.bodies[2]), &body) != nil || body.Phrase != `"[!другая]"` {
		t.Fatal(r.bodies)
	}
}

func TestSparseTopRows(t *testing.T) {
	top, fail := parseTop([]byte(`{"results":[{"phrase":"пропуск"},{"phrase":"ноль","count":"0"}],"associations":[]}`), "p", "p")
	if fail != nil || top.TotalCount != nil || !top.MissingResults || top.MissingAssociations || len(top.Results) != 1 || top.Results[0] != (TopRow{"ноль", 0}) {
		t.Fatal(top, fail)
	}
	for _, data := range []string{"null", `{"error":"denied"}`, `{"results":null}`, `{"associations":[{}]}`} {
		if _, fail := parseTop([]byte(data), "p", "p"); fail == nil {
			t.Fatal(data)
		}
	}
}

func TestInvalidTop(t *testing.T) {
	for _, count := range []string{`"-1"`, `"1.2"`, `"bad"`, `"9007199254740992"`, `null`, `0`, `""`, `"+1"`} {
		for _, format := range []string{`{"totalCount":%s,"results":[],"associations":[]}`, `{"totalCount":"1","results":[{"phrase":"p","count":%s}],"associations":[]}`, `{"totalCount":"1","results":[],"associations":[{"phrase":"p","count":%s}]}`} {
			call, r := topFixture(t)
			r.data = []byte(fmt.Sprintf(format, count))
			if top, fail := call.GetTop("p", "broad", "all", 50); fail == nil || fail.Code != model.InvalidProviderData || top != nil {
				t.Fatal(string(r.data), top, fail)
			}
		}
	}
}

func TestTopFailures(t *testing.T) {
	call, r := topFixture(t)
	for _, n := range []int{0, 2001} {
		if _, fail := call.GetTop("p", "broad", "all", n); fail == nil || fail.Code != model.InvalidArgument {
			t.Fatal(fail)
		}
	}
	if _, fail := call.GetTop("p", "broad", "other", 1); fail == nil || fail.Code != model.InvalidArgument {
		t.Fatal(fail)
	}
	if _, fail := call.GetTop("!p", "broad", "all", 1); fail == nil || fail.Code != model.UnsupportedMatch {
		t.Fatal(fail)
	}
	if len(r.methods) != 0 {
		t.Fatal(r.methods)
	}
	r.failure = &provider.Failure{Code: model.RateLimited, Status: 429}
	for range 2 {
		if _, fail := call.GetTop("p", "broad", "all", 1); fail != r.failure {
			t.Fatal(fail)
		}
	}
	if len(r.methods) != 2 {
		t.Fatal(r.methods)
	}
}

func TestProviderFieldLengths(t *testing.T) {
	for _, size := range []int{400, 401} {
		text := strings.Repeat("я", size)
		_, valid := parseRows([]wireRow{{Phrase: text, Count: wireCount{new(int64(1))}}})
		if valid != (size == 400) {
			t.Errorf("phrase size %d: valid=%t", size, valid)
		}
		for _, child := range []node{{ID: text, Label: "city"}, {ID: "city", Label: text}} {
			r, cfg := fixture(t)
			data, err := json.Marshal(map[string][]node{"regions": {{ID: "123", Label: "Россия", Children: []node{child}}}})
			if err != nil {
				t.Fatal(err)
			}
			r.tree = data
			_, fail := NewCall(t.Context(), r, budget.New(nil, 0), cfg, "RU").Resolve()
			if (fail == nil) != (size == 400) || fail != nil && fail.Code != model.InvalidProviderData {
				t.Errorf("region size %d: %v", size, fail)
			}
		}
	}
}
