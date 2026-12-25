// Package match aligns the steps of two builds, so that each step can be
// compared with the same step of the other build.
package match

// Relation says how a step of one build relates to the other build.
type Relation string

const (
	// Same means that both builds have the step, in the same order.
	Same Relation = "same"
	// Moved means that both builds have the step, in another order.
	Moved Relation = "moved"
	// Replaced means that the steps have different text and the same
	// instruction, in the same place.
	Replaced Relation = "replaced"
	// Added means that only the pull request's build has the step.
	Added Relation = "added"
	// Removed means that only the base build has the step.
	Removed Relation = "removed"
)

// Pair is a step of the base build with its step of the pull request's build.
type Pair struct {
	// Base and PR are indexes in the Steps of each build's snapshot.Platform.
	// Base is -1 for Added, and PR is -1 for Removed.
	Base, PR int
	Relation Relation
}
