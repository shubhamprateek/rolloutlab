package main

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestBucketDistributionRangeBoundariesAndCollisions(t *testing.T) {
	d := newBucketDistribution()
	for _, r := range []comparisonRow{
		{Before: decision{Bucket: 0, Eligible: true, Enabled: true}, After: decision{Bucket: 999, Eligible: true}},
		{Before: decision{Bucket: 999}, After: decision{Bucket: 1000, Eligible: true, Enabled: true}},
		{Before: decision{Bucket: 999}, After: decision{Bucket: 9999}},
		{Before: decision{Bucket: 9999, Eligible: true}, After: decision{Bucket: 9999}},
	} {
		d.record(r)
	}
	if d.ChangedBucket != 3 || d.Ranges[0].Before != (bucketCounts{Sampled: 3, Eligible: 1, Enabled: 1}) ||
		d.Ranges[0].After != (bucketCounts{Sampled: 1, Eligible: 1}) ||
		d.Ranges[1].After != (bucketCounts{Sampled: 1, Eligible: 1, Enabled: 1}) ||
		d.Ranges[9].Before != (bucketCounts{Sampled: 1, Eligible: 1}) ||
		d.Ranges[9].After != (bucketCounts{Sampled: 2}) {
		t.Fatalf("wrong distribution: %+v", d)
	}
	for i, r := range d.Ranges {
		if r.Start != i*1000 || r.End != (i+1)*1000 {
			t.Fatalf("wrong range: %+v", r)
		}
		if i >= 2 && i <= 8 && (r.Before != (bucketCounts{}) || r.After != (bucketCounts{})) {
			t.Fatal("empty range not zero")
		}
	}
}

func TestBucketDistributionReconcilesSample(t *testing.T) {
	for _, n := range []int{1, 12, maxSubjects} {
		for _, namespace := range []string{"v1", "v2"} {
			t.Run(fmt.Sprintf("%d/%s", n, namespace), func(t *testing.T) {
				a, b := cfg(1234), cfg(10000)
				a.Rules = []rule{{"region", "north"}}
				b.Rules = []rule{{"tier", "pro"}}
				b.CohortVersion = namespace
				subjects := demo(n)
				got, err := compare(compareInput{Before: a, After: b, Subjects: subjects})
				if err != nil {
					t.Fatal(err)
				}
				d := got.BucketDistribution
				var before, after bucketCounts
				changed := 0
				for _, r := range d.Ranges {
					var wantBefore, wantAfter bucketCounts
					for _, row := range got.Rows {
						if row.Before.Bucket >= r.Start && row.Before.Bucket < r.End {
							wantBefore.Sampled++
							if row.Before.Eligible {
								wantBefore.Eligible++
							}
							if row.Before.Enabled {
								wantBefore.Enabled++
							}
						}
						if row.After.Bucket >= r.Start && row.After.Bucket < r.End {
							wantAfter.Sampled++
							if row.After.Eligible {
								wantAfter.Eligible++
							}
							if row.After.Enabled {
								wantAfter.Enabled++
							}
						}
					}
					if r.Before != wantBefore || r.After != wantAfter {
						t.Fatalf("bad range: %+v", r)
					}
					before.Sampled += r.Before.Sampled
					before.Eligible += r.Before.Eligible
					before.Enabled += r.Before.Enabled
					after.Sampled += r.After.Sampled
					after.Eligible += r.After.Eligible
					after.Enabled += r.After.Enabled
				}
				for _, row := range got.Rows {
					if row.Before.Bucket != row.After.Bucket {
						changed++
					}
				}
				if before != (bucketCounts{n, got.Summary.BeforeEligible, got.Summary.BeforeEnabled}) ||
					after != (bucketCounts{n, got.Summary.AfterEligible, got.Summary.AfterEnabled}) ||
					d.ChangedBucket != changed || (namespace == "v1" && changed != 0) {
					t.Fatalf("did not reconcile: %+v", d)
				}
				for i, j := 0, len(subjects)-1; i < j; i, j = i+1, j-1 {
					subjects[i], subjects[j] = subjects[j], subjects[i]
				}
				reordered, err := compare(compareInput{Before: a, After: b, Subjects: subjects})
				if err != nil || reordered.BucketDistribution != d {
					t.Fatal("distribution depends on row order", err)
				}
			})
		}
	}
}

func TestBucketDistributionHTTP(t *testing.T) {
	res := call(t, "POST", "/api/compare", "application/json", validRequest)
	var got struct {
		Distribution bucketDistribution `json:"bucketDistribution"`
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil {
		t.Fatal("missing HTTP distribution")
	}
	var sampled, enabled int
	for _, r := range got.Distribution.Ranges {
		sampled += r.Before.Sampled
		enabled += r.After.Enabled
	}
	if sampled != 1 || enabled != 1 || got.Distribution.ChangedBucket != 0 {
		t.Fatal(got)
	}
}
