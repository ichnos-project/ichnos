package compare

import (
	"cmp"
	"slices"

	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// Limits bound what a comparison looks at and lists, because the author of a
// pull request controls the size of its build record.
type Limits struct {
	// Variables caps the environment changes of one step. Many steps can share
	// one environment of thousands of variables, so without a cap a small
	// record could make a result of many gigabytes.
	Variables int
	// Compared caps the variables that are compared by name, because each step
	// can pair two large environments that no other step pairs.
	Compared int
	// Redacted caps the redacted lines of one instruction that a line is
	// checked against. With more of them, any line can be one.
	Redacted int
}

// DefaultLimits returns the limits that Builds uses.
func DefaultLimits() Limits {
	return Limits{Variables: 20, Compared: 10_000_000, Redacted: 100}
}

// Builds compares two builds, one platform at a time.
func Builds(base, pr *snapshot.Snapshot) *Result {
	return BuildsWithin(base, pr, DefaultLimits())
}

// BuildsWithin is Builds with other limits.
func BuildsWithin(base, pr *snapshot.Snapshot, lim Limits) *Result {
	r := pairPlatforms(base, pr)
	for i := range r.Platforms {
		p := &r.Platforms[i]
		b, q := &base.Platforms[p.Base], &pr.Platforms[p.PR]
		p.Steps = compareSteps(b, q, match.Steps(b, q), &lim)
	}
	return r
}

// pairPlatforms says whether two builds can be compared, and pairs their
// platforms, without their Steps.
func pairPlatforms(base, pr *snapshot.Snapshot) *Result {
	r := &Result{Status: report.StatusCompared, Platforms: []Platform{}, NotCompared: []string{}}
	inBase, inPR := withSteps(base), withSteps(pr)
	switch {
	case len(inBase) == 0:
		r.Status = report.StatusBaseNoSteps
		return r
	case len(inPR) == 0:
		r.Status = report.StatusPRNoSteps
		return r
	case base.FingerprintVersion != pr.FingerprintVersion:
		r.Status = report.StatusFingerprintVersions
		return r
	}
	for len(inBase) > 0 || len(inPR) > 0 {
		var order int
		switch {
		case len(inBase) == 0:
			order = 1
		case len(inPR) == 0:
			order = -1
		default:
			order = cmp.Compare(base.Platforms[inBase[0]].Platform, pr.Platforms[inPR[0]].Platform)
		}
		switch {
		case order < 0:
			r.NotCompared = append(r.NotCompared, base.Platforms[inBase[0]].Platform)
			inBase = inBase[1:]
		case order > 0:
			r.NotCompared = append(r.NotCompared, pr.Platforms[inPR[0]].Platform)
			inPR = inPR[1:]
		default:
			b, p := &base.Platforms[inBase[0]], &pr.Platforms[inPR[0]]
			// Two names that redaction changed can be equal when the
			// platforms are not.
			if b.Withheld || p.Withheld {
				r.NotCompared = append(r.NotCompared, p.Platform)
			} else {
				r.Platforms = append(r.Platforms, Platform{Base: inBase[0], PR: inPR[0]})
			}
			inBase, inPR = inBase[1:], inPR[1:]
		}
	}
	r.NotCompared = slices.Compact(r.NotCompared)
	if len(r.Platforms) == 0 {
		r.Status = report.StatusNoCommonPlatform
	}
	return r
}

// withSteps returns the indexes of the platforms that have steps.
func withSteps(s *snapshot.Snapshot) []int {
	var out []int
	for i := range s.Platforms {
		if len(s.Platforms[i].Steps) > 0 {
			out = append(out, i)
		}
	}
	return out
}
