package explain

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strings"

	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// stepKeys are what the records show of BuildKit's cache key for each step of
// one build. Content that they do not identify counts as equal to any other, so
// two steps whose keys differ here are certain to have other keys in BuildKit.
type stepKeys struct {
	// own covers the step without its inputs.
	own []snapshot.Fingerprint
	// shape covers own and the inputs that BuildKit keys by their definition,
	// and full also the content that the records identify. identified says which
	// content that is.
	shape, full, identified []snapshot.Fingerprint
	// openInputs is true for a step whose inputs these do not describe in full,
	// so that only own tells it from another.
	openInputs []bool
	// depth is how many steps the longest chain of keyed inputs before a step
	// has, or unknownDepth. Steps with one cache key have one depth, also when
	// something in the chain is withheld.
	depth []int
	// outside covers what a step shows when redaction may have changed its
	// command and other fields: its operation and its environment. place covers
	// the shape of its inputs too.
	outside, place []snapshot.Fingerprint
}

const (
	// unknownDepth is the depth of a step that has, or is, an instruction that
	// may or may not key its only input.
	unknownDepth = -1
	// anyDepth stands for the depths of all steps.
	anyDepth = -2
)

// depthsLike returns the depths that a step with the same cache key as one of
// depth d can have.
func depthsLike(d int) []int {
	if d == unknownDepth {
		return []int{anyDepth}
	}
	return []int{d, unknownDepth}
}

func keysOf(p *snapshot.Platform, envs []snapshot.Fingerprint) *stepKeys {
	lists := make([][]snapshot.Fingerprint, 6)
	for i := range lists {
		lists[i] = make([]snapshot.Fingerprint, len(p.Steps))
	}
	k := &stepKeys{
		own: lists[0], shape: lists[1], full: lists[2], identified: lists[3], outside: lists[4], place: lists[5],
		openInputs: make([]bool, len(p.Steps)), depth: make([]int, len(p.Steps)),
	}
	for i := range p.Steps {
		s := &p.Steps[i]
		b := appendText(appendText(nil, string(s.Op)), string(s.SourceKind))
		if s.Environment >= 0 {
			b = append(b, envs[s.Environment][:]...)
		}
		k.outside[i] = sha256.Sum256(b)
		b = append(b, s.Fingerprints.Command[:]...)
		k.own[i] = sha256.Sum256(append(b, s.Fingerprints.Other[:]...))
		k.addInputs(p.Steps, i)
	}
	return k
}

func (k *stepKeys) addInputs(steps []snapshot.Step, i int) {
	s := &steps[i]
	keyed, content := splitInputs(s)
	// A source that is not an image has content that its definition does not
	// settle, and an instruction that is not known may not copy its only input.
	unclear := s.Op == snapshot.OpFile && len(s.Inputs) == 1 && obeysNoCache(s) == sometimes
	k.openInputs[i] = unclear || s.Op == snapshot.OpSource && s.SourceKind != snapshot.SourceImage
	if unclear {
		k.depth[i] = unknownDepth
	}
	shape, full := []byte{}, slices.Clone(k.own[i][:])
	var identified []byte
	for _, in := range keyed {
		if k.depth[in] == unknownDepth {
			k.depth[i] = unknownDepth
		} else if k.depth[i] != unknownDepth {
			k.depth[i] = max(k.depth[i], k.depth[in]+1)
		}
		k.openInputs[i] = k.openInputs[i] || k.openInputs[in] || steps[in].Withheld
		shape = append(shape, k.shape[in][:]...)
		full = append(full, k.full[in][:]...)
		identified = append(identified, k.identified[in][:]...)
	}
	k.place[i] = sha256.Sum256(append(slices.Clone(shape), k.outside[i][:]...))
	k.shape[i] = sha256.Sum256(append(shape, k.own[i][:]...))
	for _, in := range content {
		f := contentOf(&steps[in])
		full = append(full, f[:]...)
		identified = append(identified, 0)
		if !f.IsZero() {
			identified[len(identified)-1] = 1
		}
	}
	k.full[i], k.identified[i] = sha256.Sum256(full), sha256.Sum256(identified)
}

// contentOf returns what identifies the content of a step that another copies or
// mounts: the digest of a download, or the definition of a here-document. It is
// zero when the records do not identify it.
func contentOf(s *snapshot.Step) snapshot.Fingerprint {
	switch {
	case s.Withheld:
		return snapshot.Fingerprint{}
	case s.SourceKind == snapshot.SourceHTTP:
		return s.Material
	case compare.IsDocument(s):
		return s.Fingerprints.Command
	}
	return snapshot.Fingerprint{}
}

func appendText(b []byte, text string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(text))), text...)
}

// hashEnvironments returns a hash of each environment of the two builds. It
// leaves out the values that a step of either withholds, as they can be any.
func hashEnvironments(base, pr *snapshot.Platform) (b, p []snapshot.Fingerprint) {
	unknown := map[string]bool{}
	nameUnknown := false
	for _, side := range [...]*snapshot.Platform{base, pr} {
		for _, env := range side.Environments {
			for _, v := range env {
				if v.Withheld {
					unknown[v.Name] = true
					nameUnknown = nameUnknown || compare.Redacted(v.Name)
				}
			}
		}
	}
	hash := func(side *snapshot.Platform) []snapshot.Fingerprint {
		out := make([]snapshot.Fingerprint, len(side.Environments))
		if nameUnknown {
			return out
		}
		for i, env := range side.Environments {
			var b []byte
			for _, v := range env {
				b = appendText(b, v.Name)
				if !unknown[v.Name] {
					b = append(b, v.Value[:]...)
				}
			}
			out[i] = sha256.Sum256(b)
		}
		return out
	}
	return hash(base), hash(pr)
}

// known says, for each step of the pull request's build, whether a step of the
// base build may have the same cache key.
type known struct {
	maybe []bool
	// withheld is true when something withheld is why.
	withheld []bool
	// like is the only step of the base build with the same definition, or none, or
	// several.
	like []int
}

// several stands for more than one step.
const several = -2

func knownSteps(base, pr *snapshot.Platform) known {
	baseEnvs, prEnvs := hashEnvironments(base, pr)
	b, p := keysOf(base, baseEnvs), keysOf(pr, prEnvs)

	// alike is what base steps with one own key, or one shape, have in common.
	type alike struct {
		open, withheld bool
		// identified is that of the first of them, and mixed is true when that
		// of another differs.
		identified snapshot.Fingerprint
		mixed      bool
	}
	type ownAt struct {
		own   snapshot.Fingerprint
		depth int
	}
	owns, shapes := map[ownAt]alike{}, map[snapshot.Fingerprint]alike{}
	full := map[snapshot.Fingerprint]bool{}
	like := map[snapshot.Fingerprint]int{}
	lines := baseLines{}
	for i := range base.Steps {
		s := &base.Steps[i]
		command := runCommand(s)
		lines.add(s, command, place{shape: b.place[i]})
		for _, d := range [...]int{b.depth[i], anyDepth} {
			lines.add(s, command, place{shape: b.outside[i], depth: d})
			o := owns[ownAt{b.own[i], d}]
			owns[ownAt{b.own[i], d}] = alike{open: o.open || b.openInputs[i], withheld: o.withheld || s.WithheldAncestor}
		}
		if b.openInputs[i] {
			lines.add(s, command, place{shape: b.outside[i], depth: b.depth[i], open: true})
		}
		full[b.full[i]] = true
		if _, ok := like[b.own[i]]; ok {
			like[b.own[i]] = several
		} else {
			like[b.own[i]] = i
		}
		g, ok := shapes[b.shape[i]]
		if !ok {
			g.identified = b.identified[i]
		}
		g.mixed = g.mixed || g.identified != b.identified[i]
		shapes[b.shape[i]] = g
	}

	out := known{maybe: make([]bool, len(pr.Steps)), withheld: make([]bool, len(pr.Steps)), like: slices.Repeat([]int{none}, len(pr.Steps))}
	for i := range pr.Steps {
		if n, ok := like[p.own[i]]; ok {
			out.like[i] = n
		}
		s := &pr.Steps[i]
		command := runCommand(s)
		held := !p.openInputs[i] && lines.mayHold(s, command, place{shape: p.place[i]})
		sameOwn, ownWithheld := false, s.WithheldAncestor
		for _, d := range depthsLike(p.depth[i]) {
			// The inputs of an open step can be those of any other. A step that
			// is not open can only be an open one, or one with its own inputs.
			held = held || lines.mayHold(s, command, place{shape: p.outside[i], depth: d, open: !p.openInputs[i]})
			o, ok := owns[ownAt{p.own[i], d}]
			sameOwn = sameOwn || ok && (o.open || p.openInputs[i])
			ownWithheld = ownWithheld || o.withheld
		}
		g, sameShape := shapes[p.shape[i]]
		switch {
		case held:
			out.maybe[i], out.withheld[i] = true, true
		case sameOwn:
			out.maybe[i], out.withheld[i] = true, ownWithheld
		default:
			out.maybe[i] = full[p.full[i]] || sameShape && (g.mixed || g.identified != p.identified[i])
		}
	}
	return out
}

// place is where a step can be: a hash of its inputs, or a depth when they are
// not known in full.
type place struct {
	shape snapshot.Fingerprint
	depth int
	// open is true for a place that holds only steps with open inputs.
	open bool
}

// maxRedacted is how many redacted lines in one place a line is compared with.
const maxRedacted = 100

// baseLines holds the lines of the base build in each place. It tells whether a
// line can be one of them when redaction changed the step of either.
type baseLines map[place]*placeLines

type placeLines struct {
	// commands is true for the command of a withheld step, and false for one
	// that only other steps have.
	commands map[string]bool
	// unsure is true when the text of a step does not give its command, and
	// unsureWithheld when that of a withheld step does not.
	unsure, unsureWithheld bool
	// withheld is true when a step is withheld.
	withheld bool
	// redacted are the commands that redaction changed, up to maxRedacted and
	// one more.
	redacted []compare.Pattern
}

func (l baseLines) add(s *snapshot.Step, command string, at place) {
	p := l[at]
	if p == nil {
		p = &placeLines{commands: map[string]bool{}}
		l[at] = p
	}
	p.withheld = p.withheld || s.Withheld
	switch {
	case command == "":
		p.unsure, p.unsureWithheld = true, p.unsureWithheld || s.Withheld
	case !s.Withheld || !compare.Redacted(command):
		p.commands[command] = p.commands[command] || s.Withheld
	case len(p.redacted) <= maxRedacted:
		p.redacted = append(p.redacted, compare.NewPattern(command))
	}
}

func (l baseLines) mayHold(s *snapshot.Step, command string, at place) bool {
	p := l[at]
	switch {
	case p == nil:
		return false
	case command == "" || s.Withheld && compare.Redacted(command):
		return s.Withheld || p.withheld
	case p.unsureWithheld || s.Withheld && p.unsure || len(p.redacted) > maxRedacted:
		return true
	}
	if withheld, ok := p.commands[command]; ok && (withheld || s.Withheld) {
		return true
	}
	return slices.ContainsFunc(p.redacted, func(r compare.Pattern) bool { return r.Matches(command) })
}

// runCommand returns the command of a RUN step, with one space for each run of
// white space. Two steps with other commands have other cache keys. The options
// before a command do not show that, because a mount from another stage can have
// the same content. It returns "" when the text may not give the command, as in
// the exec form, with a here-document, where redaction may cover the end of a
// line or for a step of an ONBUILD instruction, and for any other instruction:
// two copies with other text can have one key.
func runCommand(s *snapshot.Step) string {
	if s.Op != snapshot.OpExec || match.Keyword(s.Text) != "RUN" {
		return ""
	}
	text := strings.ReplaceAll(s.Text, "\\\n", "")
	if strings.Contains(text, "\n") || strings.Contains(text, "<<") || compare.LineEndRedacted(text) {
		return ""
	}
	words := strings.Fields(text)
	if !strings.EqualFold(words[0], "RUN") {
		return ""
	}
	words = words[1:]
	for len(words) > 0 && strings.HasPrefix(words[0], "--") {
		if compare.Redacted(words[0]) || strings.ContainsAny(words[0], "\"'\\") {
			return ""
		}
		words = words[1:]
	}
	if len(words) == 0 || strings.HasPrefix(words[0], "[") {
		return ""
	}
	return strings.Join(words, " ")
}
