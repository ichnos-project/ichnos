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
	r := &Result{Status: report.StatusCompared, GitDiff: report.GitDiffNotRequested, Platforms: []Platform{}, NotCompared: []report.NotCompared{}}
	inBase, baseWithheld := withSteps(base)
	inPR, prWithheld := withSteps(pr)
	switch {
	case len(inBase)+len(baseWithheld) == 0:
		r.Status = report.StatusBaseNoSteps
		return r
	case len(inPR)+len(prWithheld) == 0:
		r.Status = report.StatusPRNoSteps
		return r
	case base.FingerprintVersion != pr.FingerprintVersion:
		r.Status = report.StatusFingerprintVersions
		return r
	}
	// A platform without a partner can be one whose name the other build
	// withheld, because each build redacts with the credentials that it knows.
	onlyInBase, onlyInPR := report.ReasonOnlyInBase, report.ReasonOnlyInPR
	if len(prWithheld) > 0 {
		onlyInBase = report.ReasonNameWithheld
	}
	if len(baseWithheld) > 0 {
		onlyInPR = report.ReasonNameWithheld
	}
	skip := func(s *snapshot.Snapshot, reason report.Reason, platforms ...int) {
		for _, i := range platforms {
			r.NotCompared = append(r.NotCompared, report.NotCompared{Platform: s.Platforms[i].Platform, Reason: reason})
		}
	}
	skip(base, report.ReasonNameWithheld, baseWithheld...)
	skip(pr, report.ReasonNameWithheld, prWithheld...)
	for len(inBase) > 0 && len(inPR) > 0 {
		switch order := cmp.Compare(base.Platforms[inBase[0]].Platform, pr.Platforms[inPR[0]].Platform); {
		case order < 0:
			skip(base, onlyInBase, inBase[0])
			inBase = inBase[1:]
		case order > 0:
			skip(pr, onlyInPR, inPR[0])
			inPR = inPR[1:]
		default:
			r.Platforms = append(r.Platforms, Platform{Base: inBase[0], PR: inPR[0]})
			inBase, inPR = inBase[1:], inPR[1:]
		}
	}
	skip(base, onlyInBase, inBase...)
	skip(pr, onlyInPR, inPR...)
	slices.SortFunc(r.NotCompared, func(x, y report.NotCompared) int {
		return cmp.Or(cmp.Compare(x.Platform, y.Platform), cmp.Compare(x.Reason, y.Reason))
	})
	r.NotCompared = slices.Compact(r.NotCompared)
	if len(r.Platforms) == 0 {
		r.Status = report.StatusNoCommonPlatform
	}
	return r
}

// withSteps returns the indexes of the platforms that have steps: those with
// the name that the build record gives, which no two share, and those whose
// name redaction changed.
func withSteps(s *snapshot.Snapshot) (named, withheld []int) {
	for i := range s.Platforms {
		switch p := &s.Platforms[i]; {
		case len(p.Steps) == 0:
		case p.Withheld:
			withheld = append(withheld, i)
		default:
			named = append(named, i)
		}
	}
	return named, withheld
}
