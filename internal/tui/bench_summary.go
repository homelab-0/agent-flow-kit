package tui

import (
	"fmt"
	"sort"
	"strings"
)

// BenchCoverage counts exactly the rows in the current filter. Trial
// results are independent observations, never extra leaderboard scores.
type BenchCoverage struct {
	Total     int `json:"total"`
	Measured  int `json:"measured"`
	Inferred  int `json:"inferred"`
	Estimated int `json:"estimated"`
	Stale     int `json:"stale"`
	Unrated   int `json:"unrated"`
	Free      int `json:"free"`
	Local     int `json:"local"`
	Tested    int `json:"tested"`
}

func Coverage(rows []BenchRow) BenchCoverage {
	c := BenchCoverage{Total: len(rows)}
	for _, r := range rows {
		switch r.Basis {
		case "measured":
			c.Measured++
		case "inferred":
			c.Inferred++
		case "stale":
			c.Stale++
		case "unrated":
			c.Unrated++
		default:
			c.Estimated++
		}
		if r.Cost == "local" {
			c.Local++
		}
		if r.Cost == "free" {
			c.Free++
		}
		if r.Trial != nil {
			c.Tested++
		}
	}
	return c
}

func (c BenchCoverage) Text() string {
	s := fmt.Sprintf("%d measured", c.Measured)
	if c.Inferred > 0 {
		s += fmt.Sprintf(" · %d inferred", c.Inferred)
	}
	if c.Stale > 0 {
		s += fmt.Sprintf(" · %d stale", c.Stale)
	}
	return s + fmt.Sprintf(" · %d estimated · %d unrated", c.Estimated, c.Unrated)
}

func (r BenchRow) DisplayScore(personal bool) *float64 {
	if !personal || r.Score == nil || r.Adjustment == nil {
		return r.Score
	}
	x := *r.Score + *r.Adjustment
	return &x
}

func (r BenchRow) TrialText() string {
	if r.Trial == nil {
		return ""
	}
	return fmt.Sprintf("%d/%d", r.Trial.Passed, len(r.Trial.Results))
}

// SortBench sorts a copy of the filtered inventory. A trial score only
// orders the explicit tested view. The public score is never overwritten.
func SortBench(rows []BenchRow, personal, tested bool) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if tested && a.Trial != nil && b.Trial != nil && a.Trial.Passed != b.Trial.Passed {
			return a.Trial.Passed > b.Trial.Passed
		}
		x, y := a.DisplayScore(personal), b.DisplayScore(personal)
		if x == nil {
			return false
		}
		return y == nil || *x > *y
	})
}

func (r BenchRow) Details() string {
	fields := []string{r.Harness, r.Source, r.Endpoint, r.Price, r.Note, r.Evidence}
	if r.Basis == "measured" {
		fields = append(fields, r.Confidence)
	}
	if r.Rank != nil && r.Listed > 0 {
		fields = append(fields, fmt.Sprintf("rank %.0f of %d fetched rows", *r.Rank, r.Listed))
	}
	if r.Synced != "" {
		fields = append(fields, "synced "+r.Synced)
	}
	if len(r.Measured) > 0 {
		fields = append(fields, "Measured for "+strings.Join(r.Measured, ", "))
	}
	if r.Adjustment != nil {
		fields = append(fields, fmt.Sprintf("%+.2f from %d runs", *r.Adjustment, r.Seen))
	}
	if r.Trial != nil {
		hits := []string{}
		for _, result := range r.Trial.Results {
			if !result.Passed {
				hits = append(hits, result.Name)
			}
		}
		fields = append(fields, r.Trial.Suite+" "+r.TrialText()+" on "+r.Trial.At.Format("2006-01-02"))
		if len(hits) > 0 {
			fields = append(fields, "missed "+strings.Join(hits, ", "))
		}
	}
	var out []string
	for _, s := range fields {
		if s != "" {
			out = append(out, s)
		}
	}
	return CleanOutput(strings.Join(out, " · "))
}
