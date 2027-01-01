package main

const (
	bucketRangeWidth = 1000
	bucketRangeCount = 10
)

// Each range counts subjects, not distinct occupied hash buckets. In particular,
// two subjects with the same bucket both contribute to the observed counts.
type bucketCounts struct {
	Sampled  int `json:"sampled"`
	Eligible int `json:"eligible"`
	Enabled  int `json:"enabled"`
}

func (c *bucketCounts) record(d decision) {
	c.Sampled++
	if d.Eligible {
		c.Eligible++
	}
	if d.Enabled {
		c.Enabled++
	}
}

type bucketRange struct {
	Start  int          `json:"startInclusive"`
	End    int          `json:"endExclusive"`
	Before bucketCounts `json:"before"`
	After  bucketCounts `json:"after"`
}

type bucketDistribution struct {
	Ranges        [bucketRangeCount]bucketRange `json:"ranges"`
	ChangedBucket int                           `json:"changedBucket"`
}

func newBucketDistribution() bucketDistribution {
	var out bucketDistribution
	for i := range out.Ranges {
		out.Ranges[i].Start = i * bucketRangeWidth
		out.Ranges[i].End = (i + 1) * bucketRangeWidth
	}
	return out
}

// Record the already evaluated decisions, including ineligible subjects. The
// two distributions use their own namespaces, so a subject may change ranges.
// ChangedBucket counts exact bucket changes even within the same range.
func (d *bucketDistribution) record(row comparisonRow) {
	d.Ranges[row.Before.Bucket/bucketRangeWidth].Before.record(row.Before)
	d.Ranges[row.After.Bucket/bucketRangeWidth].After.record(row.After)
	if row.Before.Bucket != row.After.Bucket {
		d.ChangedBucket++
	}
}
