// Package report is the model of a comparison of two builds: which steps of a
// pull request's build missed the cache, and why.
//
// Its JSON form is a versioned contract, described in docs/report.md. The Go
// API is unstable until Ichnos v1.0.
//
// Step.Text, Platform.Platform, NotCompared.Platform, Cache.NoCacheStages and
// Change.Name come from the build records or the repository, which the author of
// a pull request controls. A renderer must escape each of them for where it
// writes them.
//
// Nothing reads a stored report yet, and decoding an untrusted one with
// encoding/json is not safe: it checks no version, enum value or list length.
package report

import "github.com/ichnos-project/ichnos/pkg/snapshot"

// SchemaVersion is the version of the JSON form of a Report that this package
// describes. It changes with any change to that form, as a field added,
// removed, renamed or retyped, or a new enum value.
const SchemaVersion = 1

// Report is the comparison of a pull request's build with its base build. Its
// lists are empty, never nil, when they hold nothing.
type Report struct {
	SchemaVersion int `json:"schemaVersion"`
	// Status says whether the builds were compared. Unless it is
	// StatusCompared, an empty Platforms does not mean that nothing missed.
	Status Status `json:"status"`
	// BaseProvenance and PRProvenance say why a build has no steps to compare,
	// for StatusBaseNoSteps and StatusPRNoSteps.
	BaseProvenance snapshot.ProvenanceState `json:"baseProvenance"`
	PRProvenance   snapshot.ProvenanceState `json:"prProvenance"`
	// GitDiff says whether the report could name changed files.
	GitDiff GitDiff `json:"gitDiff"`
	Cache   Cache   `json:"cache"`
	// Platforms are the platforms that both builds have, sorted by platform.
	Platforms []Platform `json:"platforms"`
	// NotCompared are the platforms that could not be paired, sorted by platform.
	// Redaction can leave several with one name: those with the same reason too
	// are one entry.
	NotCompared []NotCompared `json:"notCompared"`
}

// NotCompared is a target platform that was not compared.
type NotCompared struct {
	Platform string `json:"platform"`
	Reason   Reason `json:"reason"`
}

// Reason is why a platform was not compared.
type Reason string

// The reasons that a platform of one build has no partner in the other.
const (
	// ReasonOnlyInBase and ReasonOnlyInPR mean that only the base build, or the
	// pull request's, has steps for the platform.
	ReasonOnlyInBase Reason = "only-in-base"
	ReasonOnlyInPR   Reason = "only-in-pr"
	// ReasonNameWithheld means that redaction changed the platform's name, or a
	// name in the other build that may be this platform's. Both builds may have
	// the platform.
	ReasonNameWithheld Reason = "name-withheld"
)

// Status says whether two builds were compared, and if not, why.
type Status string

// The outcomes of asking to compare two builds.
const (
	StatusCompared Status = "compared"
	// StatusBaseNoSteps and StatusPRNoSteps mean that Ichnos read no step
	// definitions from the record of the base build, or of the pull request's.
	// StatusBaseNoSteps comes first when both have none.
	StatusBaseNoSteps Status = "base-no-steps"
	StatusPRNoSteps   Status = "pr-no-steps"
	// StatusFingerprintVersions means that different versions of Ichnos made
	// the two snapshots, so every step would look changed.
	StatusFingerprintVersions Status = "fingerprint-versions-differ"
	// StatusNoCommonPlatform means that no platform could be paired.
	// Report.NotCompared says why.
	StatusNoCommonPlatform Status = "no-common-platform"
)

// GitDiff says whether the commits of the two builds were compared, and if not,
// why. Unless it is GitDiffCompared, the absence of a ChangeFile says nothing.
type GitDiff string

// The outcomes of asking for the files that changed between the two commits.
const (
	GitDiffCompared GitDiff = "compared"
	// GitDiffNotRequested means that no repository was given.
	GitDiffNotRequested GitDiff = "not-requested"
	// GitDiffBaseNoCommit and GitDiffPRNoCommit mean that the record of the base
	// build, or of the pull request's, names no commit. In each pair of outcomes,
	// that of the base build comes first when both apply.
	GitDiffBaseNoCommit GitDiff = "base-no-commit"
	GitDiffPRNoCommit   GitDiff = "pr-no-commit"
	// GitDiffBaseDirty and GitDiffPRDirty mean that a build had changes that were
	// not committed, so its commit does not say what it copied.
	GitDiffBaseDirty GitDiff = "base-dirty"
	GitDiffPRDirty   GitDiff = "pr-dirty"
	// GitDiffBaseNotFound and GitDiffPRNotFound mean that the repository does not
	// hold a commit, as a shallow clone may not.
	GitDiffBaseNotFound GitDiff = "base-not-found"
	GitDiffPRNotFound   GitDiff = "pr-not-found"
	// GitDiffTooLarge means that too many files differ, or that Git took too long.
	GitDiffTooLarge GitDiff = "too-large"
)

// Cache says whether the pull request's build received a cache.
type Cache struct {
	State CacheState `json:"state"`
	// Imports are the caches that the build was asked to import.
	Imports []CacheImport `json:"imports"`
	// FailedImports is how many of the imports reported an error. BuildKit
	// does not say which.
	FailedImports int `json:"failedImports"`
	// NoCache is true when the build was asked not to use the cache for any
	// stage, as --no-cache asks.
	NoCache bool `json:"noCache"`
	// NoCacheStages are the stages that --no-cache-filter named.
	NoCacheStages []string `json:"noCacheStages"`
	// ImportMillis and ExportMillis are how long at least one cache import, or
	// export, was running. Time when several ran counts once. One is left out
	// when the record does not give it a start and a later end. 0 means that none
	// is left, or that the time is under a millisecond.
	ImportMillis int64 `json:"importMillis"`
	ExportMillis int64 `json:"exportMillis"`
}

// CacheImport is one cache that the build was asked to import.
type CacheImport struct {
	Type snapshot.CacheType `json:"type"`
}

// CacheState says whether a cache arrived.
type CacheState string

const (
	// CacheUsed means that at least one step used the cache.
	CacheUsed CacheState = "used"
	// CacheNoImport means that no step used the cache and the record shows no
	// import. An import of an empty local cache leaves no trace in a record.
	CacheNoImport CacheState = "no-import"
	// CacheAllFailed means that no step used the cache and every import
	// reported an error.
	CacheAllFailed CacheState = "all-imports-failed"
	// CacheNotUsed means that an import worked and no step used it.
	CacheNotUsed CacheState = "not-used"
)

// Platform is the comparison for one target platform.
type Platform struct {
	Platform string `json:"platform"`
	// Hits is how many steps used the cache, or were not needed because every
	// step that reads them used it.
	Hits int `json:"hits"`
	// Misses are the steps that did not, in Dockerfile order. A step that
	// loads a source, as a FROM line does, is never one.
	Misses []Miss `json:"misses"`
}

// Miss is a step that did not use the cache.
type Miss struct {
	Step  Step  `json:"step"`
	Cause Cause `json:"cause"`
	// Follows is the index in Platform.Misses of the first miss that the step
	// descends from, in Dockerfile order, when Cause is CauseEarlierMiss, and -1
	// otherwise.
	Follows int `json:"follows"`
	// Changes are the changes that Ichnos found, those that explain the
	// miss first. With CauseInputChanged at least one of them is certain to
	// make the step miss. With any other cause they only say what differs: a
	// step whose cause is CauseEarlierMiss lists its own.
	Changes []Change `json:"changes"`
	// OmittedChanges is how many more changes were found than Changes lists.
	OmittedChanges int `json:"omittedChanges"`
	// Possible are the causes that the records cannot tell apart, when Cause is
	// CauseUnknown. With any other cause it is empty, or PossibleNotExamined
	// alone when a limit kept changes from being found.
	Possible []Possible `json:"possible"`
	// Millis is how long the step ran, or 0 when the record does not say or the
	// time is under a millisecond. Steps can run at the same time, and platforms
	// can share a step, which is then a miss of each, so a sum can be longer than
	// the build.
	Millis int64 `json:"millis"`
}

// Step is a step as its Dockerfile has it.
type Step struct {
	// Text is the instruction as one line, without the body of a here-document
	// and with credentials removed.
	Text string `json:"text"`
	// Lines are the lines that the instruction spans, in the Dockerfile of the build that
	// the step belongs to.
	Lines snapshot.Lines `json:"lines"`
}

// Cause is why a step missed the cache.
type Cause string

const (
	// CauseInputChanged means that an input of the step, or of a step before
	// it that is not a miss itself, changed, and that no step of the base build
	// can have the same cache key.
	CauseInputChanged Cause = "input-changed"
	// CauseEarlierMiss means that the step descends from another miss.
	CauseEarlierMiss Cause = "earlier-miss"
	// CauseNoCache means that the build was asked not to use the cache, so
	// BuildKit did not look for the step, whether or not it changed.
	CauseNoCache Cause = "no-cache"
	// CauseEvicted means that the step was in the cache, but its result could
	// not be loaded.
	CauseEvicted Cause = "evicted"
	// CauseNoCacheImport means that nothing about the step changed, and the
	// build imported no cache.
	CauseNoCacheImport Cause = "no-cache-import"
	// CauseCacheImportFailed means that nothing about the step changed, and
	// every cache import failed.
	CauseCacheImportFailed Cause = "cache-import-failed"
	// CauseCacheNotUsed means that nothing about the step changed, and that a
	// cache was imported and no step used it.
	CauseCacheNotUsed Cause = "cache-not-used"
	// CauseIncompleteCache means that nothing about the step changed, and the
	// cache did not hold it.
	CauseIncompleteCache Cause = "incomplete-cache"
	// CauseUnknown means that the records hold too little to tell.
	CauseUnknown Cause = "unknown"
)

// Change is one input that differs between the two builds.
type Change struct {
	Kind ChangeKind `json:"kind"`
	// Name is the variable's name for ChangeEnvironment, the path from the root of
	// the repository for ChangeFile, and empty otherwise.
	Name string `json:"name,omitempty"`
	// Step is the step that changed: the one that missed, or one before it. It
	// is a step of the base build for ChangeRemoved, and of the pull request's
	// build otherwise.
	Step Step `json:"step"`
}

// ChangeKind is what changed.
type ChangeKind string

// The kinds of change. The first four are about the Dockerfile line itself.
const (
	ChangeInstruction ChangeKind = "instruction"
	ChangeAdded       ChangeKind = "added"
	ChangeRemoved     ChangeKind = "removed"
	ChangeMoved       ChangeKind = "moved"
	// ChangeBaseImage is the image that a FROM line loads. It can change when
	// the line does not, as with a build argument in its name.
	ChangeBaseImage ChangeKind = "base-image"
	// ChangeEnvironment is a variable that was added, removed or given another
	// value, by an ENV or ARG line or by a build argument.
	ChangeEnvironment ChangeKind = "environment"
	// ChangeRemoteSource is another file behind a URL, another URL or another
	// Git repository, or one that only one of the builds reads. Another commit
	// is not one, because it does not show that a file that the step reads
	// changed.
	ChangeRemoteSource ChangeKind = "remote-source"
	// ChangeFile is a file that differs between the commits of the two builds, and
	// that the step copies or mounts from a local build context.
	ChangeFile ChangeKind = "file"
	// ChangeOther is another field of the step, such as its user or a mount. A
	// snapshot does not say which.
	ChangeOther ChangeKind = "other-field"
)

// Possible is a cause that the records can neither show nor rule out.
type Possible string

// The causes that can be left when a step's cause is CauseUnknown.
const (
	// PossibleSourceContent is a file that the step, or a step before it, copies
	// or mounts, or another path in what it reads.
	PossibleSourceContent Possible = "source-content"
	// PossibleGeneratedFile stands for PossibleSourceContent when Git shows no
	// change at the paths that are copied or mounted. What Git does not show there
	// may have changed, as a generated file or what a link leads to.
	PossibleGeneratedFile Possible = "generated-file"
	// PossibleIgnorePatterns is a .dockerignore file, which did change. It may
	// belong to what a step before this one copies.
	PossibleIgnorePatterns Possible = "ignore-patterns"
	// PossibleRemoteSource is a download or a Git repository that the step, or
	// a step before it, reads.
	PossibleRemoteSource Possible = "remote-source"
	// PossibleNoCache is a --no-cache that may cover the step: the records do not
	// say whether BuildKit applies it to the step's instruction.
	PossibleNoCache Possible = "no-cache"
	// PossibleNoCacheFilter is a --no-cache-filter that may cover the step. A
	// snapshot does not say which stage a step is in.
	PossibleNoCacheFilter Possible = "no-cache-filter"
	// PossibleWithheldInput is an input that redaction removed, or that the build
	// record does not identify.
	PossibleWithheldInput Possible = "withheld-input"
	// PossibleNotExamined is a change that Ichnos did not look for, because the
	// builds are over a limit, or one before the step that it can neither name
	// nor tie to the miss.
	PossibleNotExamined     Possible = "not-examined"
	PossibleIncompleteCache Possible = "incomplete-cache"
)
