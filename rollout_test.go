package main

import (
	"fmt"
	"testing"
)

func number(n int) *int { return &n }
func cfg(n int) config {
	return config{FlagKey: "checkout-ui", CohortVersion: "v1", BasisPoints: number(n)}
}
func demo(n int) []subject {
	out := make([]subject, n)
	for i := range out {
		out[i] = subject{ID: fmt.Sprintf("demo-%04d", i+1), Region: []string{"north", "south", "east", "west"}[i%4], Tier: []string{"free", "pro", "enterprise"}[i%3]}
	}
	return out
}

func TestStableBucketAndMonotonicExpansion(t *testing.T) {
	if got := bucket(cfg(1000), "demo-0001"); got != 5061 {
		t.Fatalf("hash fixture: got %d want 5061", got)
	}
	subjects := demo(1000)
	for _, s := range subjects {
		first, second := evaluate(cfg(1000), s), evaluate(cfg(3000), s)
		if first.Bucket != second.Bucket || first.Bucket < 0 || first.Bucket >= 10000 {
			t.Fatal("unstable/out-of-range bucket")
		}
		if first.Enabled && !second.Enabled {
			t.Fatal("monotonic rollout removed an ID")
		}
		if evaluate(cfg(0), s).Enabled || !evaluate(cfg(10000), s).Enabled {
			t.Fatal("wrong endpoint behavior")
		}
		// Check exact bucket boundary, not rounding approximation.
		if evaluate(cfg(first.Bucket), s).Enabled || !evaluate(cfg(first.Bucket+1), s).Enabled {
			t.Fatal("bucket boundary")
		}
	}
}

func TestCompareAndEligibility(t *testing.T) {
	subjects := demo(100)
	a, b := cfg(2500), cfg(7000)
	a.Rules = []rule{{"region", "north"}}
	b.Rules = []rule{{"region", "north"}, {"tier", "pro"}}
	got, err := compare(compareInput{Before: a, After: b, Subjects: subjects})
	if err != nil {
		t.Fatal(err)
	}
	s := got.Summary
	if got.Algorithm != algorithm || !got.SameBucketing || got.SampleSize != 100 || len(got.Rows) != 100 {
		t.Fatal("wrong scope")
	}
	if s.BeforeEnabled != s.StayedEnabled+s.Removed || s.AfterEnabled != s.StayedEnabled+s.NewlyEnabled ||
		s.StayedEnabled+s.StayedDisabled+s.NewlyEnabled+s.Removed != 100 || s.BeforeEligible != 25 {
		t.Fatalf("incorrect counters: %+v", s)
	}
	for _, r := range got.Rows {
		if r.Before.Bucket != r.After.Bucket {
			t.Fatal("rule changed bucket")
		}
		expected := r.Subject.Region == "north" && r.Subject.Tier == "pro"
		if r.After.Eligible != expected {
			t.Fatal("wrong AND eligibility")
		}
		if !expected && (r.After.Enabled || r.After.Reason != "rule_mismatch" || r.After.FailedRule == "") {
			t.Fatal("wrong failed rule")
		}
	}
	changed := cfg(7000)
	changed.CohortVersion = "v2"
	got, err = compare(compareInput{Before: a, After: changed, Subjects: subjects})
	if err != nil || got.SameBucketing {
		t.Fatal("cohort version was not distinguished")
	}
	anyChanged := false
	for _, r := range got.Rows {
		if r.Before.Bucket != r.After.Bucket {
			anyChanged = true
		}
	}
	if !anyChanged {
		t.Fatal("version didn't change any buckets")
	}
}

func TestInvalidInputs(t *testing.T) {
	base := compareInput{Before: cfg(0), After: cfg(10000), Subjects: demo(1)}
	cases := []func(*compareInput){
		func(i *compareInput) { i.Before.BasisPoints = nil },
		func(i *compareInput) { i.Before.BasisPoints = number(-1) },
		func(i *compareInput) { i.After.BasisPoints = number(10001) },
		func(i *compareInput) { i.Before.FlagKey = "BAD" },
		func(i *compareInput) { i.After.CohortVersion = "" },
		func(i *compareInput) { i.Before.Rules = []rule{{"role", "admin"}} },
		func(i *compareInput) { i.Before.Rules = []rule{{"region", "north"}, {"region", "west"}} },
		func(i *compareInput) { i.After.Rules = []rule{{"tier", "unknown"}} },
		func(i *compareInput) { i.Subjects = nil },
		func(i *compareInput) { i.Subjects = demo(1001) },
		func(i *compareInput) { i.Subjects = []subject{{"not-demo", "north", "free"}} },
		func(i *compareInput) { i.Subjects = []subject{{"demo-1", "unknown", "free"}} },
		func(i *compareInput) { i.Subjects = append(i.Subjects, i.Subjects[0]) },
	}
	for n, change := range cases {
		i := base
		change(&i)
		if _, err := compare(i); err == nil {
			t.Fatalf("accepted invalid case %d", n)
		}
	}
}

func TestSegmentImpactPartitionsSample(t *testing.T) {
	before, after := cfg(10000), cfg(10000)
	before.Rules = []rule{{"region", "north"}}
	after.Rules = []rule{{"tier", "pro"}}
	subjects := []subject{
		{"demo-1", "north", "free"}, {"demo-2", "north", "pro"},
		{"demo-3", "south", "pro"}, {"demo-4", "east", "enterprise"},
	}
	got, err := compare(compareInput{Before: before, After: after, Subjects: subjects})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Segments) != 12 {
		t.Fatalf("got %d segments", len(got.Segments))
	}
	want := map[[2]string]summary{
		{"north", "free"}:      {BeforeEligible: 1, BeforeEnabled: 1, Removed: 1},
		{"north", "pro"}:       {BeforeEligible: 1, AfterEligible: 1, BeforeEnabled: 1, AfterEnabled: 1, StayedEnabled: 1},
		{"south", "pro"}:       {AfterEligible: 1, AfterEnabled: 1, NewlyEnabled: 1},
		{"east", "enterprise"}: {StayedDisabled: 1},
	}
	var total int
	for i, segment := range got.Segments {
		key := [2]string{segment.Region, segment.Tier}
		if segment.Region != []string{"north", "south", "east", "west"}[i/3] ||
			segment.Tier != []string{"free", "pro", "enterprise"}[i%3] {
			t.Fatalf("unexpected order: %+v", segment)
		}
		if segment.Summary != want[key] {
			t.Fatalf("segment %v: got %+v want %+v", key, segment.Summary, want[key])
		}
		s := segment.Summary
		if segment.SampleSize != s.NewlyEnabled+s.Removed+s.StayedEnabled+s.StayedDisabled {
			t.Fatalf("segment size mismatch: %+v", segment)
		}
		total += segment.SampleSize
	}
	if total != len(subjects) || got.Summary != (summary{BeforeEligible: 2, AfterEligible: 2,
		BeforeEnabled: 2, AfterEnabled: 2, NewlyEnabled: 1, Removed: 1, StayedEnabled: 1, StayedDisabled: 1}) {
		t.Fatalf("summary mismatch: %+v", got.Summary)
	}
	// The entire segment table is independent of input order.
	for i, j := 0, len(subjects)-1; i < j; i, j = i+1, j-1 {
		subjects[i], subjects[j] = subjects[j], subjects[i]
	}
	reordered, err := compare(compareInput{Before: before, After: after, Subjects: subjects})
	if err != nil {
		t.Fatal(err)
	}
	for i := range got.Segments {
		if got.Segments[i] != reordered.Segments[i] {
			t.Fatal("segment table depends on subject order")
		}
	}
}

func TestTargetingCoverageSeparatesRulesFromSampleAndRollout(t *testing.T) {
	before, after := cfg(0), cfg(10000)
	before.Rules = []rule{{"region", "north"}}
	after.Rules = []rule{{"region", "west"}, {"tier", "enterprise"}}
	subjects := []subject{
		{"demo-1", "north", "free"},
		{"demo-2", "north", "free"},
		{"demo-3", "south", "pro"},
	}
	got, err := compare(compareInput{Before: before, After: after, Subjects: subjects})
	if err != nil {
		t.Fatal(err)
	}
	want := coverageReport{
		Before: targetingCoverage{TargetedSegments: 3, ObservedSegments: 1, UnobservedSegments: 2},
		After:  targetingCoverage{TargetedSegments: 1, ObservedSegments: 0, UnobservedSegments: 1},
	}
	if got.TargetingCoverage != want {
		t.Fatalf("coverage = %+v, want %+v", got.TargetingCoverage, want)
	}
	if got.Summary.BeforeEnabled != 0 || got.Summary.AfterEligible != 0 {
		t.Fatalf("targeting was confused with rollout or observations: %+v", got.Summary)
	}
	for _, seg := range got.Segments {
		if seg.BeforeTargeted != (seg.Region == "north") ||
			seg.AfterTargeted != (seg.Region == "west" && seg.Tier == "enterprise") {
			t.Fatalf("wrong targeting for %+v", seg)
		}
		if seg.SampleSize == 0 && seg.Summary != (summary{}) {
			t.Fatalf("empty segment has observed counts: %+v", seg)
		}
	}
}

func TestTargetingCoverageForCompleteGrid(t *testing.T) {
	for _, n := range []int{1, 12, 1000} {
		got, err := compare(compareInput{Before: cfg(0), After: cfg(10000), Subjects: demo(n)})
		if err != nil {
			t.Fatal(err)
		}
		count := min(n, 12)
		want := targetingCoverage{TargetedSegments: 12, ObservedSegments: count, UnobservedSegments: 12 - count}
		if got.TargetingCoverage != (coverageReport{Before: want, After: want}) {
			t.Fatalf("sample %d: coverage %+v", n, got.TargetingCoverage)
		}
	}
}
