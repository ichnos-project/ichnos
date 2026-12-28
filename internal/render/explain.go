package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ichnos-project/ichnos/pkg/report"
)

// explanation is a cause in words. Each string is one or more whole sentences.
type explanation struct {
	why string
	// details are the changes when there are several, or the causes that are left
	// when the records cannot tell.
	details []string
	// unproven are changes that may not be the cause, shown after unprovenIntro.
	unproven []string
	advice   []string
}

const unprovenIntro = "Ichnos found these changes, and they do not prove what caused this miss:"

// explain says when a limit kept changes from being found. For a cause that is
// unknown, that is one of the possible causes.
func explain(m *report.Miss, cache *report.Cache) explanation {
	e := explainCause(m, cache)
	if m.Cause != report.CauseUnknown && slices.Contains(m.Possible, report.PossibleNotExamined) {
		e.details = append(e.details, "Ichnos did not compare everything before this step, so it may have changes that are not listed.")
	}
	return e
}

func explainCause(m *report.Miss, cache *report.Cache) explanation {
	switch m.Cause {
	case report.CauseInputChanged:
		return explainChanges(m)
	case report.CauseEarlierMiss:
		return explanation{why: "A step before it missed the cache."}
	case report.CauseNoCache:
		return explanation{
			why:    "The build was asked not to use the cache.",
			advice: []string{noCacheAdvice},
		}
	case report.CauseEvicted:
		return explanation{
			why:    "The step was in the cache, but BuildKit could not load its result.",
			advice: []string{"Run the build again. If this keeps happening, check whether the cache storage deletes entries, by size or by age."},
		}
	case report.CauseNoCacheImport:
		return explanation{
			why:    "The build record shows no cache import, and no step used a cache.",
			advice: []string{"Set `--cache-from` to the place where the base build exports its cache. If it is set to a local directory, check that the directory is not empty."},
		}
	case report.CauseCacheImportFailed:
		return explanation{why: importFailed, advice: []string{importFailedAdvice}}
	case report.CauseCacheNotUsed:
		return explanation{why: cacheNotUsed, advice: []string{cacheNotUsedAdvice}}
	case report.CauseIncompleteCache:
		return explanation{
			why:    "Nothing about this step changed, and the cache did not hold it.",
			advice: []string{incompleteAdvice(cache)},
		}
	case report.CauseUnknown:
	}
	return explainUnknown(m, cache)
}

const (
	noCacheAdvice      = "Remove `--no-cache`, or the `no-cache` setting of your build action, to use the cache again."
	importFailed       = "Every cache import of this build failed."
	importFailedAdvice = "Check that the cache in `--cache-from` exists, and that this build is signed in and allowed to read it."
	cacheNotUsed       = "The build imported a cache, and no step used it."
	cacheNotUsedAdvice = "Check that `--cache-from` names the cache that the base build exports, for the same platform. If it does, check that the base build exports it with " + maxMode
	maxMode            = "`mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead."
)

func incompleteAdvice(cache *report.Cache) string {
	switch {
	case cache.State == report.CacheAllFailed:
		return importFailed + " " + importFailedAdvice
	case cache.State == report.CacheNotUsed && !cache.NoCache:
		return cacheNotUsed + " " + cacheNotUsedAdvice
	case cache.FailedImports > 0:
		return "At least one cache import of this build failed. " + importFailedAdvice
	case len(cache.Imports) == 0:
		return "The build record shows no cache import, so the builder's own cache may have dropped the step. " +
			"An import of an empty local cache leaves no trace in a record: if this build has one, check that the base build filled it."
	}
	return "Check that the base build exports its cache with " + maxMode
}

func explainUnknown(m *report.Miss, cache *report.Cache) explanation {
	e := explanation{why: "We cannot tell from the build records", unproven: changeTexts(m)}
	switch {
	case len(m.Possible) > 0:
		e.why += ". Here is what is left to check:"
	case len(m.Changes) == 0:
		e.why += ", and they give no cause to check."
	default:
		e.why += "."
	}
	for _, p := range m.Possible {
		if text := possibleText(p, cache); !slices.Contains(e.details, text) {
			e.details = append(e.details, text)
		}
	}
	return e
}

func possibleText(p report.Possible, cache *report.Cache) string {
	switch p {
	case report.PossibleSourceContent:
		return "The files that this step, or a step before it, copies or mounts may have changed. Compare them with the base branch."
	case report.PossibleGeneratedFile:
		return "Git shows no change at the paths that this step, or a step before it, copies or mounts from the build context. " +
			"A file there that is not in Git, such as a generated one, may have changed, or one that a symbolic link leads to."
	case report.PossibleIgnorePatterns:
		return "The `.dockerignore` patterns changed, which may change the files that this step, or a step before it, copies. Check what the new patterns let in or leave out."
	case report.PossibleRemoteSource:
		return "The content that this step, or a step before it, gets from a URL or a Git repository may have changed. Check whether that address always gives the same content."
	case report.PossibleNoCache:
		return "The build was asked not to use the cache, which may cover this step. " + noCacheAdvice
	case report.PossibleNoCacheFilter:
		if len(cache.NoCacheStages) == 0 {
			return "A `--no-cache-filter` may cover this step. Check which stages it names."
		}
		return "The build was asked not to use the cache for some stages, and this step may be in one of them: " + codeSpans(cache.NoCacheStages) + "."
	case report.PossibleWithheldInput:
		return "An input of this step, or of a step before it, may have changed. " +
			"The build record does not identify it, or Ichnos left it out because it may hold a credential, so compare the settings of these steps yourself."
	case report.PossibleNotExamined:
		return "Something before this step may have changed that Ichnos could not name, or did not look for because the builds are too large. Compare the Dockerfile up to this step with the base branch."
	case report.PossibleIncompleteCache:
		return "The cache may not have held this step. " + incompleteAdvice(cache)
	}
	return "There may be a cause that this version of Ichnos does not know."
}

func explainChanges(m *report.Miss) explanation {
	if len(m.Changes) == 0 {
		return explanation{why: "An input of this step changed, and the report does not say which."}
	}
	var e explanation
	for _, c := range m.Changes {
		if advice := changeAdvice(c.Kind); !slices.Contains(e.advice, advice) {
			e.advice = append(e.advice, advice)
		}
	}
	if len(m.Changes) == 1 {
		e.why = strings.Join(changeTexts(m), " ")
		return e
	}
	e.why = "More than one input changed."
	e.details = changeTexts(m)
	return e
}

// changeTexts describes the first changes of m, and counts the others.
func changeTexts(m *report.Miss) []string {
	var texts []string
	for _, c := range m.Changes[:min(len(m.Changes), maxListed)] {
		texts = append(texts, changeText(c, m.Step))
	}
	if more := len(m.Changes) - maxListed; more > 0 {
		texts = append(texts, fmt.Sprintf("Changes that are only in the JSON report: %d.", more))
	}
	if m.OmittedChanges > 0 {
		texts = append(texts, fmt.Sprintf("Changes that Ichnos found and left out of both reports: %d.", m.OmittedChanges))
	}
	if slices.ContainsFunc(m.Changes, func(c report.Change) bool { return c.Kind == report.ChangeEnvironment }) {
		texts = append(texts, "If a variable is new or gone, another setting of its step may have changed too.")
	}
	return texts
}

func changeText(c report.Change, missed report.Step) string {
	line := "this line"
	if c.Step != missed {
		line = where(c.Step) + " (" + codeSpan(c.Step.Text) + ")"
	}
	switch c.Kind {
	case report.ChangeInstruction:
		return "The text of " + line + " is not the same as in the base build."
	case report.ChangeAdded:
		return "The base build did not run " + line + " here. If the line is not new, something before it in its stage may have changed."
	case report.ChangeRemoved:
		return "The base build had a step before this one that this build does not have: " + where(c.Step) + " of its Dockerfile (" + codeSpan(c.Step.Text) + ")."
	case report.ChangeMoved:
		return capitalize(line) + " is in another place than in the base build."
	case report.ChangeBaseImage:
		return "The base image of " + line + " is not the same as in the base build."
	case report.ChangeEnvironment:
		return "The variable " + codeSpan(c.Name) + " was added, removed or given another value, which changes " + line + "."
	case report.ChangeRemoteSource:
		return "The address that " + line + " loads from, or the content there, is not the same as in the base build."
	case report.ChangeFile:
		return "The file " + codeSpan(c.Name) + " is not the same in the commits of the two builds, and " + line + " reads it."
	case report.ChangeOther:
		return "Another setting of " + line + " changed, such as its user or a mount. Ichnos cannot say which."
	}
	return "Something about " + line + " changed that this version of Ichnos does not know."
}

func changeAdvice(k report.ChangeKind) string {
	switch k {
	case report.ChangeInstruction, report.ChangeAdded, report.ChangeRemoved, report.ChangeMoved:
		return "If you meant to change the Dockerfile here, there is nothing to fix. Lines that change often cost less when they come after the slow ones."
	case report.ChangeBaseImage:
		return "If you meant to update the base image, there is nothing to fix. If you did not, compare the image with the one on the base branch. If the line names it only by tag, the tag may have moved: pin the image by digest."
	case report.ChangeEnvironment:
		return "If the value changes on every build, as a build number or a date does, set the variable as late in the Dockerfile as you can."
	case report.ChangeRemoteSource:
		return "If you meant to load the new content, there is nothing to fix. If you did not, use an address that names a fixed version or commit."
	case report.ChangeFile:
		return "If you meant to change the files, there is nothing to fix. If the image does not need them, list them in `.dockerignore` or copy fewer files."
	case report.ChangeOther:
	}
	return "Compare this step's settings with the base build, starting with `USER`, `WORKDIR` and `RUN --mount`."
}
