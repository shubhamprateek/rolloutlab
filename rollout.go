package main

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"regexp"
)

const algorithm = "rolloutlab-sha256-v1"
const maxSubjects = 1000

var namePattern = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
var idPattern = regexp.MustCompile("^demo-[a-z0-9-]{1,40}$")

type rule struct {
	Attribute string `json:"attribute"`
	Equals    string `json:"equals"`
}

type config struct {
	FlagKey       string `json:"flagKey"`
	CohortVersion string `json:"cohortVersion"`
	BasisPoints   *int   `json:"basisPoints"`
	Rules         []rule `json:"rules,omitempty"`
}

type subject struct {
	ID     string `json:"id"`
	Region string `json:"region"`
	Tier   string `json:"tier"`
}

type compareInput struct {
	Before   config    `json:"before"`
	After    config    `json:"after"`
	Subjects []subject `json:"subjects"`
}

type decision struct {
	Bucket     int    `json:"bucket"`
	Eligible   bool   `json:"eligible"`
	Enabled    bool   `json:"enabled"`
	Reason     string `json:"reason"`
	FailedRule string `json:"failedRule,omitempty"`
}

type comparisonRow struct {
	Subject subject  `json:"subject"`
	Before  decision `json:"before"`
	After   decision `json:"after"`
	Change  string   `json:"change"`
}

type summary struct {
	BeforeEligible int `json:"beforeEligible"`
	AfterEligible  int `json:"afterEligible"`
	BeforeEnabled  int `json:"beforeEnabled"`
	AfterEnabled   int `json:"afterEnabled"`
	NewlyEnabled   int `json:"newlyEnabled"`
	Removed        int `json:"removed"`
	StayedEnabled  int `json:"stayedEnabled"`
	StayedDisabled int `json:"stayedDisabled"`
}

// A segment is one intersection of region and tier, including empty segments.
// The fixed ordering makes reports stable and easy to diff across runs.
type segmentImpact struct {
	Region         string  `json:"region"`
	Tier           string  `json:"tier"`
	SampleSize     int     `json:"sampleSize"`
	BeforeTargeted bool    `json:"beforeTargeted"`
	AfterTargeted  bool    `json:"afterTargeted"`
	Summary        summary `json:"summary"`
}

// Coverage describes the finite synthetic targeting grid, not population
// coverage or statistical confidence. Targeting is independent of percentage.
type targetingCoverage struct {
	TargetedSegments   int `json:"targetedSegments"`
	ObservedSegments   int `json:"observedSegments"`
	UnobservedSegments int `json:"unobservedSegments"`
}

func (c *targetingCoverage) record(targeted bool, sampleSize int) {
	if !targeted {
		return
	}
	c.TargetedSegments++
	if sampleSize > 0 {
		c.ObservedSegments++
	} else {
		c.UnobservedSegments++
	}
}

type coverageReport struct {
	Before targetingCoverage `json:"before"`
	After  targetingCoverage `json:"after"`
}

type report struct {
	Algorithm          string             `json:"algorithm"`
	Before             config             `json:"before"`
	After              config             `json:"after"`
	SampleSize         int                `json:"sampleSize"`
	SameBucketing      bool               `json:"sameBucketing"`
	Summary            summary            `json:"summary"`
	Rows               []comparisonRow    `json:"rows"`
	Segments           []segmentImpact    `json:"segments"`
	TargetingCoverage  coverageReport     `json:"targetingCoverage"`
	BucketDistribution bucketDistribution `json:"bucketDistribution"`
}

func allowedValue(attribute, value string) bool {
	switch attribute {
	case "region":
		return value == "north" || value == "south" || value == "east" || value == "west"
	case "tier":
		return value == "free" || value == "pro" || value == "enterprise"
	default:
		return false
	}
}

func validateConfig(c config) error {
	if !namePattern.MatchString(c.FlagKey) || !namePattern.MatchString(c.CohortVersion) {
		return errors.New("flag key and cohort version must each be 1–32 lowercase letters, digits or hyphens, beginning with a letter")
	}
	if c.BasisPoints == nil || *c.BasisPoints < 0 || *c.BasisPoints > 10000 {
		return errors.New("basisPoints must be an integer from 0 through 10000")
	}
	if len(c.Rules) > 2 {
		return errors.New("use at most two rules, one per attribute")
	}
	seen := map[string]bool{}
	for _, r := range c.Rules {
		if !allowedValue(r.Attribute, r.Equals) || seen[r.Attribute] {
			return errors.New("rules must use unique region or tier attributes and an allowed synthetic value")
		}
		seen[r.Attribute] = true
	}
	return nil
}

func validate(in compareInput) error {
	if err := validateConfig(in.Before); err != nil {
		return fmt.Errorf("before: %w", err)
	}
	if err := validateConfig(in.After); err != nil {
		return fmt.Errorf("after: %w", err)
	}
	if len(in.Subjects) == 0 || len(in.Subjects) > maxSubjects {
		return fmt.Errorf("provide 1 through %d synthetic subjects", maxSubjects)
	}
	seen := make(map[string]bool, len(in.Subjects))
	for i, s := range in.Subjects {
		if !idPattern.MatchString(s.ID) || !allowedValue("region", s.Region) || !allowedValue("tier", s.Tier) {
			return fmt.Errorf("subject %d must have a demo- ID and allowed region and tier values", i+1)
		}
		if seen[s.ID] {
			return fmt.Errorf("duplicate synthetic ID at subject %d", i+1)
		}
		seen[s.ID] = true
	}
	return nil
}

// Each string is length-prefixed in bytes. This avoids ambiguous concatenation.
// The hash namespace is stable and explicitly versioned; percentages and targeting
// never enter the hash. A fixed subject therefore keeps its bucket as percentage changes.
func bucket(c config, id string) int {
	h := sha256.New()
	var length [4]byte
	for _, part := range []string{algorithm, c.FlagKey, c.CohortVersion, id} {
		binary.BigEndian.PutUint32(length[:], uint32(len(part)))
		h.Write(length[:])
		h.Write([]byte(part))
	}
	sum := h.Sum(nil)
	// Map the first unsigned 64 bits to [0, 10000) by taking the high half
	// of the 128-bit product. No floating-point rounding at rollout boundaries.
	high, _ := bits.Mul64(binary.BigEndian.Uint64(sum[:8]), 10000)
	return int(high)
}

// failedRule returns the first mismatched targeting attribute, or empty on a match.
// Reuse it for both actual subjects and synthetic segment diagnostics.
func failedRule(c config, region, tier string) string {
	for _, r := range c.Rules {
		value := region
		if r.Attribute == "tier" {
			value = tier
		}
		if value != r.Equals {
			return r.Attribute
		}
	}
	return ""
}

func evaluate(c config, s subject) decision {
	out := decision{Bucket: bucket(c, s.ID)}
	if failed := failedRule(c, s.Region, s.Tier); failed != "" {
		out.Reason = "rule_mismatch"
		out.FailedRule = failed
		return out
	}
	out.Eligible = true
	out.Enabled = out.Bucket < *c.BasisPoints
	out.Reason = "outside_rollout"
	if out.Enabled {
		out.Reason = "in_rollout"
	}
	return out
}

func classify(before, after decision) string {
	switch {
	case before.Enabled && after.Enabled:
		return "stayed_enabled"
	case !before.Enabled && after.Enabled:
		return "newly_enabled"
	case before.Enabled && !after.Enabled:
		return "removed"
	default:
		return "stayed_disabled"
	}
}

func (s *summary) record(row comparisonRow) {
	if row.Before.Eligible {
		s.BeforeEligible++
	}
	if row.After.Eligible {
		s.AfterEligible++
	}
	if row.Before.Enabled {
		s.BeforeEnabled++
	}
	if row.After.Enabled {
		s.AfterEnabled++
	}
	switch row.Change {
	case "stayed_enabled":
		s.StayedEnabled++
	case "newly_enabled":
		s.NewlyEnabled++
	case "removed":
		s.Removed++
	case "stayed_disabled":
		s.StayedDisabled++
	}
}

func compare(in compareInput) (report, error) {
	if err := validate(in); err != nil {
		return report{}, err
	}
	out := report{Algorithm: algorithm, Before: in.Before, After: in.After, SampleSize: len(in.Subjects),
		SameBucketing:      in.Before.FlagKey == in.After.FlagKey && in.Before.CohortVersion == in.After.CohortVersion,
		Rows:               make([]comparisonRow, 0, len(in.Subjects)),
		BucketDistribution: newBucketDistribution()}
	segmentIndex := make(map[[2]string]int, 12)
	for _, region := range []string{"north", "south", "east", "west"} {
		for _, tier := range []string{"free", "pro", "enterprise"} {
			segmentIndex[[2]string{region, tier}] = len(out.Segments)
			out.Segments = append(out.Segments, segmentImpact{
				Region: region, Tier: tier,
				BeforeTargeted: failedRule(in.Before, region, tier) == "",
				AfterTargeted:  failedRule(in.After, region, tier) == "",
			})
		}
	}
	for _, subject := range in.Subjects {
		before, after := evaluate(in.Before, subject), evaluate(in.After, subject)
		row := comparisonRow{Subject: subject, Before: before, After: after, Change: classify(before, after)}
		out.Summary.record(row)
		out.BucketDistribution.record(row)
		segment := &out.Segments[segmentIndex[[2]string{subject.Region, subject.Tier}]]
		segment.SampleSize++
		segment.Summary.record(row)
		out.Rows = append(out.Rows, row)
	}
	for _, segment := range out.Segments {
		out.TargetingCoverage.Before.record(segment.BeforeTargeted, segment.SampleSize)
		out.TargetingCoverage.After.record(segment.AfterTargeted, segment.SampleSize)
	}
	return out, nil
}
