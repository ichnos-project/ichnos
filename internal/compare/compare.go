// Package compare finds what differs between the steps of two builds. It does
// not say why a step missed the cache.
package compare

import (
	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/report"
)

// Result is what differs between two builds.
type Result struct {
	Status report.Status
	// Platforms are the platforms that both builds have, sorted by platform.
	Platforms []Platform
	// NotCompared is what report.Report.NotCompared holds.
	NotCompared []report.NotCompared
	// GitDiff is what report.Report.GitDiff holds. AddFiles sets it.
	GitDiff report.GitDiff
}

// Platform is what differs for one target platform.
type Platform struct {
	// Base and PR are indexes in the Platforms of each build's snapshot.
	Base, PR int
	// Steps are the steps that have Dockerfile text, in the order of the pull
	// request's Dockerfile, with each removed step where it was.
	Steps []Step
}

// Step is what differs for one step.
type Step struct {
	match.Pair
	// Changes are the step's own, and those of the steps without Dockerfile
	// text that it reads directly, such as the download of a remote ADD. They
	// are not those of the other steps it descends from.
	Changes []report.Change
	// Omitted is how many more changes of the step were found, past the limit
	// on the variables that Changes lists.
	Omitted int
	// NotExamined is true when a limit stopped the comparison of the step's
	// environment variables, or of the files that it reads, so Changes can be
	// missing some.
	NotExamined bool
	// AncestorChanged is true when the step's ancestor fingerprints differ, so
	// the step or one it descends from changed.
	AncestorChanged bool
	// Withheld is true when either build withheld an input of the step or of
	// one it descends from. Equal fingerprints then do not show that nothing
	// changed.
	Withheld bool
	// PartnerUnsure is true when redaction can have paired the step with another
	// line of the base build.
	PartnerUnsure bool
	// IgnoreChanged is true when a build context that the step reads has other
	// .dockerignore patterns.
	IgnoreChanged bool
	// FilesSame is true when AddFiles found that none of the files that the step
	// reads from a local build context differs between the two commits.
	FilesSame bool
	// FilesDiffer is true when the changed files that AddFiles found are certain to
	// change what the step reads.
	FilesDiffer bool
}
