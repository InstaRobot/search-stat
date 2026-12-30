// Package model holds search data scoped to one tool call.
package model

import (
	"slices"
	"strconv"
	"strings"
)

type Status string

const (
	OK      Status = "ok"
	Partial Status = "partial"
	Error   Status = "error"
)

type HistoryStatus string

const (
	Ready      HistoryStatus = "ready"
	Incomplete HistoryStatus = "incomplete"
	Skipped    HistoryStatus = "skipped"
	Failed     HistoryStatus = "failed"
)

type Source string

const (
	Service         Source = "service"
	Wordstat        Source = "yandex_wordstat"
	GoogleTrendsRSS Source = "google_trends_rss"
)

type Code string

const (
	InvalidArgument     Code = "invalid_argument"
	UnsupportedMarket   Code = "unsupported_market"
	UnsupportedMatch    Code = "unsupported_match"
	UnsupportedMetric   Code = "unsupported_metric"
	NotConfigured       Code = "not_configured"
	ProviderRejected    Code = "provider_rejected"
	ProviderDenied      Code = "provider_denied"
	RateLimited         Code = "rate_limited"
	ProviderTimeout     Code = "provider_timeout"
	ProviderUnavailable Code = "provider_unavailable"
	InvalidProviderData Code = "invalid_provider_data"
	MissingCount        Code = "missing_count"
	MissingPeriod       Code = "missing_period"
	ZeroBase            Code = "zero_base"
	BudgetExhausted     Code = "budget_exhausted"
	CallLimit           Code = "call_limit"
	CandidateLimit      Code = "candidate_limit"
	HistoryLimit        Code = "history_limit"
	Deadline            Code = "deadline"
	CostUncertain       Code = "cost_uncertain"
	ConflictingCount    Code = "conflicting_count"
	LiteralOnly         Code = "literal_only"
	ResponseLimit       Code = "response_limit"
	InternalError       Code = "internal_error"
)

type Issue struct {
	Code      Code   `json:"code"`
	Source    Source `json:"source"`
	Index     *int   `json:"index"`
	Retryable bool   `json:"retryable"`
	Message   string `json:"message"`
}

// LookupIssue distinguishes transient provider failures from local limits.
func LookupIssue(source Source, code Code) Issue {
	i := Issue{Code: code, Source: source, Message: "Source lookup failed"}
	switch code {
	case InvalidArgument:
		i.Source, i.Message = Service, "Invalid lookup parameters or empty phrase"
	case UnsupportedMatch:
		i.Source, i.Message = Service, "Phrase operators are incompatible with the selected match mode"
	case MissingCount:
		i.Message = "Wordstat omitted a count. Treat it as unknown."
	case ProviderRejected:
		i.Message = "Provider rejected the request. Check parameters and endpoint before retrying."
	case RateLimited, ProviderTimeout, ProviderUnavailable:
		i.Retryable = true
	case CallLimit, BudgetExhausted, Deadline:
		i.Source, i.Message = Service, "Lookup stopped by service limit"
	case NotConfigured:
		if source == Wordstat {
			i.Source = Service
		}
		i.Message = "Источник выключен."
	}
	return i
}

func (i Issue) Error() string { return i.Message }

type Scope struct {
	Market, Device, Match, Period string
}

type CandidateKey struct {
	Scope
	Phrase string
}

type RequestKey struct {
	CandidateKey
	Method, From, To string
	NumPhrases       int
	Level            string
}

func (s Scope) spelling(phrase string) string {
	if s.Match == "raw" {
		return strings.TrimSpace(phrase)
	}
	return strings.Join(strings.Fields(phrase), " ")
}

func (s Scope) Key(phrase string) CandidateKey {
	return CandidateKey{s, strings.ToLower(s.spelling(phrase))}
}

type Point struct {
	Date  string   `json:"date"`
	Count *int64   `json:"count"`
	Share *float64 `json:"share"`
}

type OriginKind string

const (
	Seed         OriginKind = "seed"
	Results      OriginKind = "results"
	Associations OriginKind = "associations"
	RSS          OriginKind = "rss"
)

type Origin struct {
	Kind          OriginKind `json:"kind"`
	Parent        *string    `json:"parent"`
	Count         *int64     `json:"count"`
	MatchedTerm   *string    `json:"matched_term"`
	ApproxTraffic *string    `json:"approx_traffic"`
}

func equal[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func (o Origin) sameEvidence(other Origin) bool {
	return o.Kind == other.Kind && equal(o.Parent, other.Parent) && equal(o.Count, other.Count) && equal(o.MatchedTerm, other.MatchedTerm)
}

type Candidate struct {
	ID, Phrase  string
	Key         CandidateKey
	Depth       int
	Origins     []Origin
	Count30D    *int64
	CountReason Code
	CountKind   OriginKind
	History     HistoryStatus
}

func (c *Candidate) addOrigin(o Origin) {
	for _, prev := range c.Origins {
		if prev.sameEvidence(o) {
			return
		}
	}
	c.Origins = append(c.Origins, o)
	if o.Count == nil || (o.Kind != Results && o.Kind != Associations) {
		return
	}
	// Prefer results over associations. Only counts within one category can
	// contradict each other, then keep the larger.
	switch {
	case c.Count30D == nil, o.Kind == Results && c.CountKind != Results:
		c.Count30D, c.CountKind, c.CountReason = o.Count, o.Kind, ""
	case o.Kind == c.CountKind && *o.Count != *c.Count30D:
		c.CountReason = ConflictingCount
		if *o.Count > *c.Count30D {
			c.Count30D = o.Count
		}
	}
}

// direct reports whether the phrase is known other than as an association.
func (c *Candidate) direct() bool {
	return slices.ContainsFunc(c.Origins, func(o Origin) bool { return o.Kind != Associations })
}

// Candidates preserves first discovery order within a single call.
type Candidates struct {
	Items []*Candidate
	byKey map[CandidateKey]*Candidate
}

func (cs *Candidates) Add(s Scope, phrase string, depth int, origin Origin) *Candidate {
	if cs.byKey == nil {
		cs.byKey = make(map[CandidateKey]*Candidate)
	}
	key := s.Key(phrase)
	c := cs.byKey[key]
	if c == nil {
		c = &Candidate{ID: "c" + strconv.Itoa(len(cs.Items)+1), Phrase: s.spelling(phrase), Key: key, Depth: depth}
		cs.Items = append(cs.Items, c)
		cs.byKey[key] = c
	}
	// Depth follows the direct path. An association can be closer to the seed.
	if was, now := c.direct(), origin.Kind != Associations; now && !was {
		c.Depth = depth
	} else if now == was {
		c.Depth = min(c.Depth, depth)
	}
	c.addOrigin(origin)
	return c
}
