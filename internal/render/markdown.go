package render

import (
	"context"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

const (
	// maxMarkdownBytes leaves room for a publisher's own text in a GitHub
	// comment, which holds at most 65536 characters.
	maxMarkdownBytes = 60_000
	// noteBytes is room for a line that says what was left out.
	noteBytes = 200
	// maxListed is how many changes, platforms, stages or lines one list shows.
	maxListed = 5
	// maxOtherMisses is how many misses are shown for a platform after the first,
	// without those that follow from another.
	maxOtherMisses = 10
)

// Markdown writes r for the author of a pull request, as GitHub Flavored
// Markdown. It leads with the first miss of each platform, counts the misses
// that follow from it, and is short enough for one GitHub comment: what it
// leaves out, it counts.
func Markdown(ctx context.Context, w io.Writer, r *report.Report) error {
	return write(ctx, w, "Markdown", []byte(markdown(r)))
}

func markdown(r *report.Report) string {
	var b strings.Builder
	b.WriteString("## Build cache report\n\n")
	foot := footer(r)
	if r.Status != report.StatusCompared || len(r.Platforms) == 0 {
		b.WriteString("**The builds were not compared, so this report cannot say whether a step missed the cache.**\n\n")
		b.WriteString(notComparedReason(r) + "\n" + foot)
		return strings.TrimRight(b.String(), "\n") + "\n"
	}
	room := maxMarkdownBytes - len(foot) - 2*noteBytes
	firsts, roots := make([]string, len(r.Platforms)), make([][]root, len(r.Platforms))
	// The first miss of every platform comes before the other misses of any.
	reserved := 0
	for i := range r.Platforms {
		firsts[i], roots[i] = platform(&r.Platforms[i], &r.Cache)
		reserved += len(firsts[i]) + noteBytes
	}
	for i, first := range firsts {
		if b.Len()+len(first) > room {
			fmt.Fprintf(&b, "Platforms that are only in the JSON report: %d.\n\n", len(r.Platforms)-i)
			break
		}
		b.WriteString(first)
		reserved -= len(first)
		b.WriteString(otherMisses(roots[i], &r.Cache, room-b.Len()-reserved))
		reserved -= noteBytes
	}
	b.WriteString(foot)
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func notComparedReason(r *report.Report) string {
	switch r.Status {
	case report.StatusBaseNoSteps, report.StatusPRNoSteps:
		reasons := provenanceReason("base build", r.BaseProvenance) + provenanceReason("pull request's build", r.PRProvenance)
		if reasons == "" {
			reasons = "Ichnos read no steps from one of the build records.\n"
		}
		return reasons
	case report.StatusFingerprintVersions:
		return "Different versions of Ichnos read the two builds, so every step would look changed. Read both build records with the same version.\n"
	case report.StatusCompared, report.StatusNoCommonPlatform:
		if slices.ContainsFunc(r.NotCompared, func(p report.NotCompared) bool { return p.Reason == report.ReasonNameWithheld }) {
			return "Ichnos could not match the target platforms of the builds, because redaction changed a platform name. Check whether a credential of either build has a value that is part of a platform name, such as `amd64`.\n"
		}
		return "The builds have no target platform in common. Compare two builds for the same platform.\n"
	}
	return "This version of Ichnos does not know the reason that the report gives.\n"
}

func provenanceReason(build string, state snapshot.ProvenanceState) string {
	switch state {
	case snapshot.ProvenanceRead:
		return ""
	case snapshot.ProvenanceMissing:
		return "- The record of the " + build + " has no step definitions, as when a build fails. Use the record of a build that succeeded.\n"
	case snapshot.ProvenanceUnsupported:
		return "- The record of the " + build + " has provenance in a format that Ichnos does not read. Ichnos reads SLSA v1 provenance, which BuildKit records since v0.28.0.\n"
	case snapshot.ProvenanceNoSteps:
		return "- The provenance in the record of the " + build + " has no step definitions. Export the record of that build again.\n"
	}
	return "- Ichnos cannot tell whether the record of the " + build + " has step definitions.\n"
}

func footer(r *report.Report) string {
	var b strings.Builder
	b.WriteString(platformsNotCompared(r.NotCompared))
	if reason := noGitDiff(r.GitDiff); reason != "" {
		b.WriteString("Changed files are not named: " + reason + "\n\n")
	}
	var cache []string
	if r.Cache.NoCache {
		cache = append(cache, "The pull request's build ran with `--no-cache`.")
	}
	if stages := r.Cache.NoCacheStages; len(stages) > 0 {
		cache = append(cache, "The pull request's build ran with `--no-cache-filter` for these stages: "+codeSpans(stages)+".")
	}
	if n := r.Cache.FailedImports; n > 0 {
		cache = append(cache, fmt.Sprintf("Cache imports that failed: %d of %d.", n, max(n, len(r.Cache.Imports))))
	}
	if ms := r.Cache.ImportMillis; ms > 0 {
		cache = append(cache, "Cache import time: "+duration(ms)+".")
	}
	if ms := r.Cache.ExportMillis; ms > 0 {
		cache = append(cache, "Cache export time: "+duration(ms)+".")
	}
	if len(cache) > 0 {
		b.WriteString(strings.Join(cache, " ") + "\n")
	}
	return b.String()
}

func noGitDiff(d report.GitDiff) string {
	const (
		noCommit = " names no Git commit. Build from a clone of the repository, and check that the build can run `git`."
		dirty    = " ran with changes that were not committed, so its commit does not say what it copied."
		notFound = " is not in the repository that `--repo` names. A shallow clone may not have it: fetch the full history, " +
			"as `fetch-depth: 0` does for `actions/checkout`. A merge commit that GitHub made for a pull request has to be fetched by its ID."
	)
	switch d {
	case report.GitDiffCompared, report.GitDiffNotRequested, "":
		return ""
	case report.GitDiffBaseNoCommit:
		return "the record of the base build" + noCommit
	case report.GitDiffPRNoCommit:
		return "the record of the pull request's build" + noCommit
	case report.GitDiffBaseDirty:
		return "the base build" + dirty
	case report.GitDiffPRDirty:
		return "the pull request's build" + dirty
	case report.GitDiffBaseNotFound:
		return "the commit of the base build" + notFound
	case report.GitDiffPRNotFound:
		return "the commit of the pull request's build" + notFound
	case report.GitDiffTooLarge:
		return "the two commits differ too much. Ichnos stops at 100,000 files, or when Git takes more than a minute."
	}
	return "this version of Ichnos does not know the reason that the report gives."
}

func platformsNotCompared(platforms []report.NotCompared) string {
	var base, pr, withheld, others []string
	for _, p := range platforms {
		switch p.Reason {
		case report.ReasonOnlyInBase:
			base = append(base, p.Platform)
		case report.ReasonOnlyInPR:
			pr = append(pr, p.Platform)
		case report.ReasonNameWithheld:
			withheld = append(withheld, p.Platform)
		default:
			others = append(others, p.Platform)
		}
	}
	var b strings.Builder
	for _, group := range [...]struct {
		because string
		names   []string
	}{
		{"because only the base build has steps for them", base},
		{"because only the pull request's build has steps for them", pr},
		{"because redaction changed a platform name, so Ichnos could not match them", withheld},
		{"for a reason that this version of Ichnos does not know", others},
	} {
		if len(group.names) > 0 {
			b.WriteString("Platforms not compared, " + group.because + ": " + codeSpans(group.names) + ".\n\n")
		}
	}
	return b.String()
}

// platform returns the section for p up to its first miss, and the misses of p
// that follow from no other, with that one first.
func platform(p *report.Platform, cache *report.Cache) (first string, roots []root) {
	var b strings.Builder
	b.WriteString("### Platform " + codeSpan(p.Platform) + "\n\n")
	if len(p.Misses) == 0 {
		if p.Hits <= 0 {
			b.WriteString("**No step reported a cache hit or miss.**\n\n")
		} else {
			fmt.Fprintf(&b, "**No step missed the cache.** Cache hits: %d.\n\n", p.Hits)
		}
		return b.String(), nil
	}

	roots = foldMisses(p.Misses)
	miss := roots[0].miss
	fmt.Fprintf(&b, "**The first cache miss is %s:** %s\n\n", where(miss.Step), codeSpan(miss.Step.Text))
	e := explain(miss, cache)
	b.WriteString("**Why:** " + e.why + "\n\n")
	writeList(&b, e.details)
	if len(e.unproven) > 0 {
		b.WriteString("**What else differs:** " + unprovenIntro + "\n\n")
		writeList(&b, e.unproven)
	}
	if len(e.advice) > 0 {
		b.WriteString("**What to do:** " + strings.Join(e.advice, " ") + "\n\n")
	}
	if cost := roots[0].cost(); cost != "" {
		b.WriteString("**What it cost:** " + cost + "\n\n")
	}
	fmt.Fprintf(&b, "Cache hits: %d. Cache misses: %d.\n\n", max(p.Hits, 0), len(p.Misses))
	return b.String(), roots
}

func writeList(b *strings.Builder, items []string) {
	for _, item := range items {
		b.WriteString("- " + item + "\n")
	}
	if len(items) > 0 {
		b.WriteString("\n")
	}
}

// otherMisses shows the first roots after roots[0] that fit in room bytes, and
// counts the rest. It gives each piece of advice once, and none that roots[0] has.
// What it writes besides the roots fits in noteBytes.
func otherMisses(roots []root, cache *report.Cache, room int) string {
	if len(roots) < 2 {
		return ""
	}
	advised := explain(roots[0].miss, cache).advice
	roots = roots[1:]
	var b strings.Builder
	hidden := countMisses(roots)
	fmt.Fprintf(&b, "<details>\n<summary>Misses that do not follow from the first one: %d</summary>\n\n", hidden)
	empty := b.Len()
	for i := range roots[:min(len(roots), maxOtherMisses)] {
		m := roots[i].miss
		e := explain(m, cache)
		parts := append([]string{e.why}, e.details...)
		if len(e.unproven) > 0 {
			parts = append(append(parts, unprovenIntro), e.unproven...)
		}
		if cost := roots[i].cost(); cost != "" {
			parts = append(parts, cost)
		}
		advice := slices.DeleteFunc(e.advice, func(a string) bool { return slices.Contains(advised, a) })
		parts = append(parts, advice...)
		entry := fmt.Sprintf("- **%s:** %s. %s\n", capitalize(where(m.Step)), codeSpan(m.Step.Text), strings.Join(parts, " "))
		if b.Len()+len(entry) > room {
			continue
		}
		b.WriteString(entry)
		advised = append(advised, advice...)
		hidden -= countMisses(roots[i : i+1])
	}
	if b.Len() == empty {
		return fmt.Sprintf("Other misses that are only in the JSON report: %d.\n\n", hidden)
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "- Only in the JSON report: %d more.\n", hidden)
	}
	b.WriteString("\n</details>\n\n")
	return b.String()
}

// root is a miss that follows from no other, with a count of those that follow
// from it.
type root struct {
	miss      *report.Miss
	followers tally
	// shared are the followers that come after a later root. Miss.Follows names
	// only the first miss that a step descends from, so they may descend from
	// that root too.
	shared tally
	// changed are the places of the followers that have a change of their own.
	changed []string
}

// tally counts steps, and adds up how long they ran.
type tally struct {
	steps  int
	millis int64
	// untimed is true when a step does not say how long it ran.
	untimed bool
}

func (t *tally) add(m *report.Miss) {
	t.steps++
	t.untimed = t.untimed || m.Millis <= 0
	if ms := max(m.Millis, 0); ms > math.MaxInt64-t.millis {
		t.millis = math.MaxInt64
	} else {
		t.millis += ms
	}
}

// time returns the time after the words ", with", or "" when none is known.
func (t *tally) time() string {
	switch {
	case t.millis <= 0:
		return ""
	case t.untimed:
		return ", with at least " + duration(t.millis)
	}
	return ", with " + duration(t.millis)
}

// foldMisses groups misses by the one they follow from. A miss whose Follows is
// not an earlier index becomes a root, so that no miss is lost.
func foldMisses(misses []report.Miss) []root {
	var roots []root
	rootOf := make([]int, len(misses))
	for i := range misses {
		m := &misses[i]
		if m.Cause != report.CauseEarlierMiss || m.Follows < 0 || m.Follows >= i {
			rootOf[i] = len(roots)
			roots = append(roots, root{miss: m})
			continue
		}
		rootOf[i] = rootOf[m.Follows]
		r := &roots[rootOf[i]]
		r.followers.add(m)
		if rootOf[i] < len(roots)-1 {
			r.shared.add(m)
		}
		// The two steps of a COPY --link are in the same place.
		if place := where(m.Step); len(m.Changes) > 0 && !slices.Contains(r.changed[max(0, len(r.changed)-1):], place) {
			r.changed = append(r.changed, place)
		}
	}
	return roots
}

// countMisses counts the roots and the misses that follow from them.
func countMisses(roots []root) int {
	n := len(roots)
	for i := range roots {
		n += roots[i].followers.steps
	}
	return n
}

func (r *root) cost() string {
	var parts []string
	if r.miss.Millis > 0 {
		parts = append(parts, "This step ran for "+duration(r.miss.Millis)+".")
	}
	if n := r.followers.steps; n > 0 {
		text := "1 later step that builds on it missed too"
		if n > 1 {
			text = fmt.Sprintf("%d later steps that build on it missed too", n)
		}
		if time := r.followers.time(); time != "" {
			text += time + " of step time"
		}
		parts = append(parts, text+".")
	}
	if len(r.changed) > 0 {
		shown := r.changed[:min(len(r.changed), maxListed)]
		parts = append(parts, "Of those, these also have a change of their own: "+listed(shown, len(r.changed))+".")
	}
	if n := r.shared.steps; n > 0 && r.followers.millis > 0 {
		time := r.shared.time()
		if time != "" {
			time += ","
		}
		parts = append(parts, fmt.Sprintf("Fixing this step alone may not save all of that: %d of the later steps%s may also depend on another miss.", n, time))
	}
	return strings.Join(parts, " ")
}

func where(s report.Step) string {
	switch {
	case s.Lines.Start <= 0:
		return "a step with no line number"
	case s.Lines.End > s.Lines.Start:
		return fmt.Sprintf("lines %d to %d", s.Lines.Start, s.Lines.End)
	}
	return fmt.Sprintf("line %d", s.Lines.Start)
}

// capitalize is for text that starts with an ASCII letter.
func capitalize(s string) string {
	return strings.ToUpper(s[:1]) + s[1:]
}

func duration(ms int64) string {
	const second, minute, hour = 1000, 60 * 1000, 60 * 60 * 1000
	switch {
	case ms < second:
		return fmt.Sprintf("%dms", ms)
	case ms < minute:
		return fmt.Sprintf("%d.%ds", ms/second, ms%second/100)
	case ms < hour:
		return fmt.Sprintf("%dm %ds", ms/minute, ms%minute/second)
	}
	return fmt.Sprintf("%dh %dm", ms/hour, ms%hour/minute)
}
