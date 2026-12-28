package collect

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math/bits"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// withheldValue replaces each value that redaction removes. It is
	// shorter than minScrubBytes, so a later pass never scrubs it.
	withheldValue = "***"
	// minScrubBytes is the shortest known value that is scrubbed from other
	// strings. Shorter values are still withheld where they are set, but
	// removing them everywhere would destroy unrelated text.
	minScrubBytes = 4
)

// redacted is a Record with its credentials removed. It keeps only the
// fields that Ichnos uses: the build arguments, the cache settings, the
// built commit and the directories of the build contexts, each vertex's kind
// and result, each step's definition, inputs and Dockerfile text, and the
// provenance state, which says why a record has no builds. Vertex digests
// and step IDs are dropped. Other values stay in plain text until a snapshot
// hashes them.
type redacted struct {
	buildArgs []buildArg
	imports   []cacheType
	noCache   noCacheSetting
	// revision is the vcs:revision attribute, which buildx sets to the
	// commit of the build context's Git work tree.
	revision string
	// contextDirs are the vcs:localdir:<name> attributes, in the order of
	// their names before redaction.
	contextDirs []contextDir
	vertices    []redactedVertex
	builds      []redactedBuild
	provenance  provenanceState
}

// contextDir is the directory of one local build context, relative to the
// root of its Git work tree. withheld is true when redaction changed it.
type contextDir struct {
	name, dir string
	withheld  bool
}

type buildArg struct {
	name  string
	value string
	// withheld is true when the value is missing or incomplete, because its
	// name looks like a credential or part of it was redacted.
	withheld bool
}

// noCacheSetting is the no-cache attribute. stages is empty when it covers
// every stage.
type noCacheSetting struct {
	set    bool
	stages string
	// withheld is true when redaction changed the stages.
	withheld bool
}

type cacheType int

const (
	cacheUnknown cacheType = iota
	cacheLocal
	cacheRegistry
	cacheGHA
	cacheS3
	cacheAzblob
)

func (c cacheType) String() string {
	switch c {
	case cacheUnknown:
		return "unknown"
	case cacheLocal:
		return "local"
	case cacheRegistry:
		return "registry"
	case cacheGHA:
		return "gha"
	case cacheS3:
		return "s3"
	case cacheAzblob:
		return "azblob"
	}
	return fmt.Sprintf("cacheType(%d)", int(c))
}

type redactedVertex struct {
	kind vertexKind
	vertexStatus
}

type redactedBuild struct {
	platform string
	// withheld is true when redaction changed the platform.
	withheld bool
	steps    []redactedStep
}

type redactedStep struct {
	inputs []stepInput
	// op is the redacted definition as JSON, with BuildKit's key order and,
	// where nothing was redacted, BuildKit's bytes.
	op     jsontext.Value
	text   string
	lines  lineRange
	vertex int
	// material is step.material, which holds only a digest.
	material string
	// withheld is true when the step has an input whose name looks like a
	// credential, or when redaction removed or replaced any of its values, so
	// a comparison cannot tell whether that input changed.
	withheld bool
	// changedEnv are the positions, in ascending order, of the entries of
	// meta.env that redaction changed.
	changedEnv []int
}

// maxKnownBytes caps the total size of the distinct credential values that
// are removed from every other string. Their search holds about 33 bytes per
// byte of them and the set of their fragments about 36, so about 69 MiB at
// the cap, as measured with 128 values of 8 KiB (1,047,680 fragments).
const maxKnownBytes = 1 << 20

// maxStringBytes is the longest string that redaction inspects. A longer one
// is withheld whole without being read, which bounds the time and memory
// that one string takes.
const maxStringBytes = 1 << 20

// redact returns r without credentials. It never changes r, and the result
// shares no map or slice with it. A value is withheld when its name looks
// like a credential; URLs, and proxy settings with no scheme, lose their user
// information and query values; and the values of credential build
// arguments and environment variables are removed from every other string,
// because BuildKit expands them into COPY sources, ADD URLs, heredocs and
// image references. It returns a *LimitError when those values are too large
// to search for, and an error that wraps ctx.Err() when ctx ends first,
// which it checks between steps.
func redact(ctx context.Context, r *Record) (redacted, error) {
	s, err := newScrubber(r)
	if err != nil {
		return redacted{}, err
	}
	imports, err := cacheImports(r.attrs)
	if err != nil {
		return redacted{}, err
	}
	var ignored bool
	keys := slices.Sorted(maps.Keys(r.attrs))
	out := redacted{
		buildArgs:   s.buildArgs(keys, r.attrs),
		imports:     imports,
		noCache:     s.noCache(r.attrs),
		revision:    s.str(r.attrs["vcs:revision"], &ignored),
		contextDirs: s.contextDirs(keys, r.attrs),
		vertices:    make([]redactedVertex, len(r.vertices)),
		builds:      make([]redactedBuild, len(r.builds)),
		provenance:  r.provenance,
	}
	for i, v := range r.vertices {
		out.vertices[i] = redactedVertex{kind: v.kind, vertexStatus: v.vertexStatus}
	}
	for i, b := range r.builds {
		steps := make([]redactedStep, len(b.steps))
		total := 0
		for _, st := range b.steps {
			total += len(st.inputs)
		}
		inputs := make([]stepInput, total)
		for j, st := range b.steps {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return redacted{}, fmt.Errorf("redacting build record: %w", ctxErr)
			}
			if steps[j], err = s.step(st); err != nil {
				return redacted{}, err
			}
			if n := len(st.inputs); n > 0 {
				steps[j].inputs, inputs = inputs[:n:n], inputs[n:]
				copy(steps[j].inputs, st.inputs)
			}
		}
		out.builds[i] = redactedBuild{steps: steps}
		out.builds[i].platform = s.str(b.platform, &out.builds[i].withheld)
	}
	return out, nil
}

// cacheImports returns the type of each cache import. An attribute that
// cannot be read counts as one import of an unknown type, because the build
// did ask for a cache.
func cacheImports(attrs map[string]string) ([]cacheType, error) {
	raw, ok := attrs["cache-imports"]
	if !ok {
		return nil, nil
	}
	j := newJSONStreamReader(strings.NewReader(raw), jsontext.AllowInvalidUTF8(true))
	out := []cacheType{}
	err := j.elements(func() error {
		if len(out) == maxCacheImports {
			return &LimitError{What: "cache imports", Limit: maxCacheImports}
		}
		var typ string
		err := j.fields([]string{"Type"}, func(int) error {
			var err error
			typ, err = j.str()
			return err
		})
		out = append(out, parseCacheType(typ))
		return err
	})
	if err == nil {
		err = j.end()
	}
	var le *LimitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &le):
		return nil, err
	default:
		return []cacheType{cacheUnknown}, nil
	}
}

const maxCacheImports = 1000

func parseCacheType(s string) cacheType {
	switch s {
	case "local":
		return cacheLocal
	case "registry":
		return cacheRegistry
	case "gha":
		return cacheGHA
	case "s3":
		return cacheS3
	case "azblob":
		return cacheAzblob
	}
	return cacheUnknown
}

// scrubber removes the known credential values of one record from strings,
// and every run of fragmentBytes bytes of those values, as a part of one
// that the Dockerfile frontend cut. known is nil when the record has none,
// and fragments when none is as long as a run. j reads the step definitions
// one at a time, or is nil, and then each definition gets its own reader.
type scrubber struct {
	known     *knownSet
	fragments *fragmentSet
	j         *jsonReader
}

// newScrubber collects the distinct credential values of the records. It counts
// their size as it finds them, so a record cannot make it hold more than the limit.
func newScrubber(records ...*Record) (scrubber, error) {
	known := map[string]bool{}
	total := 0
	add := func(v string) error {
		if !scrubbable(v) || known[v] {
			return nil
		}
		if total += len(v); total > maxKnownBytes {
			return &LimitError{What: "bytes of credential values", Limit: maxKnownBytes}
		}
		known[v] = true
		return nil
	}
	j := newJSONReader(nil)
	for _, r := range records {
		for k, v := range r.attrs {
			if name, ok := strings.CutPrefix(k, "build-arg:"); ok && isCredentialName(name) {
				if err := add(v); err != nil {
					return scrubber{}, err
				}
			}
		}
		for _, b := range r.builds {
			for _, st := range b.steps {
				if err := forEachEnvValue(j, st.op, add); err != nil {
					return scrubber{}, err
				}
			}
		}
	}
	if len(known) == 0 {
		return scrubber{j: j}, nil
	}
	values := slices.Sorted(maps.Keys(known))
	return scrubber{known: newKnownSet(values), fragments: newFragmentSet(values), j: j}, nil
}

// scrubbable reports whether a credential value is removed from every other
// string. A value shorter than minScrubBytes is not, and neither is a word
// that switches a setting on or off: no credential is one, and removing it
// everywhere would hide unrelated flags, such as --strict-ssl=true when
// AUTH_ENABLED=true is set.
func scrubbable(v string) bool {
	if len(v) < minScrubBytes {
		return false
	}
	for _, flag := range [...]string{"true", "false", "enable", "disable", "enabled", "disabled"} {
		// Equal lengths keep the match to ASCII. EqualFold alone would also
		// match spellings such as fal\u017fe, which a credential could be.
		if len(v) == len(flag) && strings.EqualFold(v, flag) {
			return false
		}
	}
	return true
}

// forEachEnvValue calls f with the value of each credential environment
// variable in a step definition: the NAME=VALUE strings directly inside a
// list under the key env, at any depth. It reads op with j.
func forEachEnvValue(j *jsonReader, op jsontext.Value, f func(string) error) error {
	if op == nil {
		return nil
	}
	j.reset(op)
	w := envWalker{j: j, f: f}
	err := w.value(false)
	var le *LimitError
	if err != nil && !errors.As(err, &le) {
		return malformed("step definition is not valid JSON")
	}
	return err
}

type envWalker struct {
	j *jsonReader
	f func(string) error
}

// value reads the next value, which sits under the key env when underEnv
// is set.
func (w *envWalker) value(underEnv bool) error {
	switch w.j.peek() {
	case jsontext.KindBeginObject:
		if err := w.j.next(); err != nil {
			return err
		}
		for w.j.peek() != jsontext.KindEndObject {
			_, name, err := w.j.readBytes()
			if err != nil {
				return err
			}
			if err := w.value(string(name) == "env"); err != nil {
				return err
			}
		}
		return w.j.next()
	case jsontext.KindBeginArray:
		if err := w.j.next(); err != nil {
			return err
		}
		for w.j.peek() != jsontext.KindEndArray {
			if !underEnv || w.j.peek() != jsontext.KindString {
				if err := w.value(false); err != nil {
					return err
				}
				continue
			}
			_, entry, err := w.j.readString()
			if err != nil {
				return err
			}
			if name, value, ok := strings.Cut(entry, "="); ok && isCredential(name, value) {
				if err := w.f(value); err != nil {
					return err
				}
			}
		}
		return w.j.next()
	case jsontext.KindString, jsontext.KindNull, jsontext.KindFalse, jsontext.KindTrue, jsontext.KindNumber,
		jsontext.KindInvalid, jsontext.KindEndObject, jsontext.KindEndArray:
		fallthrough
	default:
		return w.j.skip()
	}
}

// buildArgs returns the build arguments among attrs, whose keys are sorted
// in keys.
func (s scrubber) buildArgs(keys []string, attrs map[string]string) []buildArg {
	var out []buildArg
	for _, k := range keys {
		name, ok := strings.CutPrefix(k, "build-arg:")
		if !ok {
			continue
		}
		var withheld bool
		a := buildArg{name: s.str(name, &withheld)}
		switch {
		case isCredentialName(name):
			withheld = true
		case isProxyName(name):
			a.value = s.proxy(attrs[k], &withheld)
		default:
			a.value = s.str(attrs[k], &withheld)
		}
		a.withheld = withheld
		out = append(out, a)
	}
	return out
}

func (s scrubber) noCache(attrs map[string]string) noCacheSetting {
	stages, ok := attrs["no-cache"]
	if !ok {
		return noCacheSetting{}
	}
	n := noCacheSetting{set: true}
	n.stages = s.str(stages, &n.withheld)
	return n
}

// contextDirs returns the directory of each local build context that buildx
// recorded among attrs, whose keys are sorted in keys. The directory of a
// context whose name looks like a credential, or whose name redaction
// changed, is withheld and left out: a step finds its context's directory
// by the redacted name, which another context can have too.
func (s scrubber) contextDirs(keys []string, attrs map[string]string) []contextDir {
	var out []contextDir
	for _, k := range keys {
		if name, ok := strings.CutPrefix(k, "vcs:localdir:"); ok {
			var d contextDir
			d.name = s.str(name, &d.withheld)
			if isCredentialName(name) {
				d.withheld = true
			}
			if !d.withheld {
				d.dir = s.str(attrs[k], &d.withheld)
			}
			out = append(out, d)
		}
	}
	return out
}

// step redacts a step, without its inputs.
func (s scrubber) step(st step) (redactedStep, error) {
	out := redactedStep{lines: st.lines, vertex: st.vertex}
	// A credential of 64 hexadecimal digits has the syntax of a digest.
	if s.holds(st.material) {
		out.withheld = true
	} else {
		out.material = st.material
	}
	op, changedEnv, err := s.op(st.op, &out.withheld)
	if err != nil {
		return redactedStep{}, err
	}
	out.op, out.changedEnv = op, changedEnv
	out.text = s.text(validText(st.text), &out.withheld)
	return out, nil
}

// op redacts a step definition in one pass. It reads the definition as a
// stream and copies it only from the first change on, so a definition that
// needs no redaction costs one copy, and memory stays proportional to the
// definition's size. A string that no rule changes keeps its original bytes.
//
// It also returns the positions of the entries of Op.exec.meta.env that it
// changed, the environment that a snapshot reads, so that the snapshot can
// withhold each of those variables: two values that redaction turns into
// the same text must not compare as equal.
func (s scrubber) op(op jsontext.Value, withheld *bool) (jsontext.Value, []int, error) {
	if op == nil {
		return nil, nil, nil
	}
	j := s.j
	if j == nil {
		j = newJSONReader(op)
	} else {
		j.reset(op)
	}
	w := opRedactor{s: s, j: j, src: op, withheld: withheld}
	if err := w.value("", atRoot); err != nil {
		return nil, nil, malformed("step definition is not valid JSON")
	}
	if w.out == nil {
		return bytes.Clone(op), w.changedEnv, nil
	}
	return append(w.out, op[w.copied:]...), w.changedEnv, nil
}

// opRedactor copies one step definition, redacting it on the way. Until a
// rule changes something, out is nil and nothing is copied.
type opRedactor struct {
	s        scrubber
	j        *jsonReader
	src      jsontext.Value
	out      []byte
	copied   int
	withheld *bool
	// changed is true when the last string read was replaced.
	changed bool
	// changedEnv are the positions of the Op.exec.meta.env entries it
	// replaced.
	changedEnv []int
}

// opPath is where the redactor is on the way to Op.exec.meta.env, the
// environment that a snapshot reads. Each state is one member deeper; an
// array, or any other member, leaves the way.
type opPath uint8

const (
	elsewhere opPath = iota
	atRoot
	atOp
	atExec
	atMeta
)

// child returns where the member k of an object at p is.
func (p opPath) child(k string) opPath {
	switch {
	case p == atRoot && k == "Op":
		return atOp
	case p == atOp && k == "exec":
		return atExec
	case p == atExec && k == "meta":
		return atMeta
	}
	return elsewhere
}

// replace puts repl in place of src[start:end].
func (w *opRedactor) replace(start, end int, repl []byte) {
	if w.out == nil {
		w.out = make([]byte, 0, len(w.src))
	}
	w.out = append(w.out, w.src[w.copied:start]...)
	w.out = append(w.out, repl...)
	w.copied = end
}

// value reads the next value, which sits under key, at.
func (w *opRedactor) value(key string, at opPath) error {
	switch w.j.peek() {
	case jsontext.KindBeginObject:
		return w.object(key, at)
	case jsontext.KindBeginArray:
		if err := w.j.next(); err != nil {
			return err
		}
		for w.j.peek() != jsontext.KindEndArray {
			if err := w.value(key, elsewhere); err != nil {
				return err
			}
		}
		return w.j.next()
	case jsontext.KindString:
		return w.string(func(x string) string { return w.s.str(x, w.withheld) })
	case jsontext.KindNull, jsontext.KindFalse, jsontext.KindTrue, jsontext.KindNumber,
		jsontext.KindInvalid, jsontext.KindEndObject, jsontext.KindEndArray:
		fallthrough
	default:
		return w.j.skip()
	}
}

// object reads the next object, which sits under parent. A key that looks
// like a credential has its whole value withheld, whatever its type, and so
// does the definition of a nested build, which holds binary LLB. The data
// of a file that a step writes, such as a heredoc, is base64, so it is
// decoded, redacted and encoded again. A member whose name a rule changes is
// left out with its comma, so that two members can never end up with one
// name.
func (w *opRedactor) object(parent string, at opPath) error {
	if err := w.j.next(); err != nil {
		return err
	}
	kept := false
	for w.j.peek() != jsontext.KindEndObject {
		rawName, k, err := w.j.readString()
		if err != nil {
			return err
		}
		nameStart := w.j.offset() - len(rawName)
		var renamed bool
		if w.s.str(k, &renamed); !renamed {
			kept = true
			if err = w.member(parent, k, at); err != nil {
				return err
			}
			continue
		}
		*w.withheld = true
		if err = w.j.skip(); err != nil {
			return err
		}
		start, end := nameStart, w.j.offset()
		switch {
		case kept:
			start, err = w.separatorBefore(nameStart, ',')
		case w.j.peek() != jsontext.KindEndObject:
			end, err = w.separatorAfter(end, ',')
		}
		if err != nil {
			return err
		}
		w.replace(start, end, nil)
	}
	return w.j.next()
}

var errNoSeparator = errors.New("JSON separator not found")

// separatorAfter returns the index just after the separator c that follows
// src[:i] with only white space between.
func (w *opRedactor) separatorAfter(i int, c byte) (int, error) {
	for ; i < len(w.src); i++ {
		switch w.src[i] {
		case c:
			return i + 1, nil
		case ' ', '\t', '\n', '\r':
		default:
			return 0, errNoSeparator
		}
	}
	return 0, errNoSeparator
}

// separatorBefore returns the index of the separator c that precedes
// src[i:] with only white space between.
func (w *opRedactor) separatorBefore(i int, c byte) (int, error) {
	for i--; i >= w.copied; i-- {
		switch w.src[i] {
		case c:
			return i, nil
		case ' ', '\t', '\n', '\r':
		default:
			return 0, errNoSeparator
		}
	}
	return 0, errNoSeparator
}

// member reads the value of the member k of an object under parent, at.
func (w *opRedactor) member(parent, k string, at opPath) error {
	isString := w.j.peek() == jsontext.KindString
	switch {
	case isCredentialName(k), parent == "build" && k == "def":
		*w.withheld = true
		start, err := w.separatorAfter(w.j.offset(), ':')
		if err != nil {
			return err
		}
		if err := w.j.skip(); err != nil {
			return err
		}
		w.replace(start, w.j.offset(), []byte(`"`+withheldValue+`"`))
		return nil
	case parent == "mkfile" && k == "data" && isString:
		return w.string(func(x string) string { return w.s.encoded(x, w.withheld) })
	case k == "args" && w.j.peek() == jsontext.KindBeginArray:
		return w.args()
	case k == "env" && w.j.peek() == jsontext.KindBeginArray:
		return w.env(at == atMeta)
	case isProxyName(k) && isString:
		return w.string(func(x string) string { return w.s.proxy(x, w.withheld) })
	case parent == "attrs" && isPathListAttr(k) && isString:
		return w.string(func(x string) string { return w.s.stringList(x, w.withheld) })
	default:
		return w.value(k, at.child(k))
	}
}

// isPathListAttr reports whether a source attribute holds a JSON list of
// paths or patterns in a string, as BuildKit encodes these
// (client/llb/source.go at v0.34.0).
func isPathListAttr(k string) bool {
	switch k {
	case "local.followpaths", "local.excludepatterns", "local.includepattern":
		return true
	}
	return false
}

// stringList redacts a JSON list of strings that is itself a string. Each
// element is decoded and redacted on its own, so that the rules see its
// text unescaped. A known value, or a fragment of one, withholds the whole
// list: it is looked for
// in the list's text, in the text of its redacted elements and in its
// decoded elements joined with ",". The last finds one that encoding/json
// escaped, as it escapes &, <, > and quotes, and one that spans elements,
// as "a","b" spans two, even when it holds a quote, a backslash or a
// control character, which both encoded forms escape. When nothing
// changes, the list keeps its original text; a list that does not decode
// is withheld whole.
func (s scrubber) stringList(x string, withheld *bool) string {
	var elems, decoded []string
	changed := false
	err := readStringList(x, func(v string) error {
		var hit bool
		decoded = append(decoded, v)
		elems = append(elems, s.str(v, &hit))
		changed = changed || hit
		return nil
	})
	if err != nil {
		*withheld = true
		return withheldValue
	}
	out := []byte{'['}
	for i, e := range elems {
		if i > 0 {
			out = append(out, ',')
		}
		if out, err = jsontext.AppendQuote(out, e); err != nil {
			*withheld = true
			return withheldValue
		}
	}
	out = append(out, ']')
	switch {
	case s.holds(x) || s.holds(string(out)) || s.holds(strings.Join(decoded, `","`)):
		*withheld = true
		return withheldValue
	case !changed:
		return x
	}
	*withheld = true
	return string(out)
}

// args reads the arguments of a command. An argument after an option that
// takes a credential, as in "--password", "x", is redacted as that
// credential, because the rules see one argument at a time.
func (w *opRedactor) args() error {
	if err := w.j.next(); err != nil {
		return err
	}
	prev := ""
	for w.j.peek() != jsontext.KindEndArray {
		if w.j.peek() != jsontext.KindString {
			prev = ""
			if err := w.value("args", elsewhere); err != nil {
				return err
			}
			continue
		}
		option := prev
		err := w.string(func(x string) string {
			prev = x
			return w.s.arg(option, x, w.withheld)
		})
		if err != nil {
			return err
		}
	}
	return w.j.next()
}

// arg redacts one argument of a command, given the argument before it.
func (s scrubber) arg(option, x string, withheld *bool) string {
	whole, afterColon := credentialOption(option)
	switch {
	case x == "" || x[0] == '-':
	case whole && isCredential(option, x):
		*withheld = true
		return withheldValue
	case afterColon:
		if user, _, ok := strings.Cut(x, ":"); ok {
			*withheld = true
			return s.str(user, withheld) + ":" + withheldValue
		}
	}
	return s.str(x, withheld)
}

// env reads a list of NAME=VALUE entries. It withholds the value of each
// entry whose name looks like a credential, and redacts proxy settings.
// When read is set, as for Op.exec.meta.env, it notes the position of each
// entry it changes.
func (w *opRedactor) env(read bool) error {
	if err := w.j.next(); err != nil {
		return err
	}
	for i := 0; w.j.peek() != jsontext.KindEndArray; i++ {
		var err error
		if w.j.peek() == jsontext.KindString {
			err = w.string(func(x string) string { return w.s.envEntry(x, w.withheld) })
			if read && w.changed {
				w.changedEnv = append(w.changedEnv, i)
			}
		} else {
			err = w.value("env", elsewhere)
		}
		if err != nil {
			return err
		}
	}
	return w.j.next()
}

// string reads the next string and replaces it when redact changes it.
// A string longer than maxStringBytes is withheld whole without being
// unquoted.
func (w *opRedactor) string(redact func(string) string) error {
	w.changed = false
	raw, err := w.j.readValue()
	if err != nil {
		return err
	}
	end := w.j.offset()
	if len(raw) > maxStringBytes {
		*w.withheld = true
		w.changed = true
		w.replace(end-len(raw), end, []byte(`"`+withheldValue+`"`))
		return nil
	}
	x, err := w.j.unquote(raw)
	if err != nil {
		return err
	}
	y := redact(x)
	if y == x {
		return nil
	}
	quoted, err := jsontext.AppendQuote(nil, y)
	if err != nil {
		return fmt.Errorf("quoting a redacted string: %w", err)
	}
	w.changed = true
	w.replace(end-len(raw), end, quoted)
	return nil
}

// envEntry redacts one NAME=VALUE entry of an environment list.
func (s scrubber) envEntry(entry string, withheld *bool) string {
	return s.scrub(entry, withheld, envRules)
}

// encoded redacts base64 data as text. Data that is not valid base64 is
// withheld, and so is data whose encoded text holds a known value or a
// fragment of one, before or after redaction, which can happen by chance.
// Only known values are checked in the encoded text, because the other
// rules would match random base64.
func (s scrubber) encoded(enc string, withheld *bool) string {
	data, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || s.holds(enc) {
		*withheld = true
		return withheldValue
	}
	var hit bool
	text := s.str(string(data), &hit)
	if !hit {
		return enc
	}
	*withheld = true
	out := base64.StdEncoding.EncodeToString([]byte(text))
	if s.holds(out) {
		return withheldValue
	}
	return out
}

// validText returns text with each run of bytes that are not valid UTF-8
// replaced by one replacement character. A Dockerfile is bytes, but JSON is
// UTF-8, so a snapshot that kept them would read back with other text. It
// runs before redaction, so that redaction reads the text that is kept: a
// replacement character can complete a known value.
func validText(text string) string {
	return strings.ToValidUTF8(text, string(utf8.RuneError))
}

// holds reports whether text holds a known value or a fragment of one.
func (s scrubber) holds(text string) bool {
	return (s.known != nil && s.known.contains(text)) || sharesFragment(s.fragments, text)
}

// isProxyName reports whether a name is a proxy setting, such as
// http_proxy, which BuildKit copies from build arguments into proxy_env.
func isProxyName(name string) bool {
	const suffix = "_proxy"
	return len(name) >= len(suffix) && strings.EqualFold(name[len(name)-len(suffix):], suffix)
}

// proxy redacts a proxy setting.
func (s scrubber) proxy(x string, withheld *bool) string {
	return s.scrub(x, withheld, proxyRules)
}

// str redacts one string, and sets *withheld when a rule applied.
func (s scrubber) str(x string, withheld *bool) string {
	return s.scrub(x, withheld, stringRules)
}

// text redacts the Dockerfile text of one instruction, which may span
// continuation lines.
func (s scrubber) text(x string, withheld *bool) string {
	return s.scrub(x, withheld, textRules)
}

// scrub removes the known values, their fragments and what the rules mark
// from x, and sets *withheld when any applied. Every rule reads x itself, and each run of
// bytes that any of them marks is replaced once, so no rule can change the
// text that another reads.
//
// When x holds a known value, the rules also read it with the known values
// replaced, because a value that BuildKit expanded into x can split what
// they look for, as a password holding a / splits a URL. Then they read the
// result while that marks more, at most maxRereads times: what one rule or
// known value removes can take a separator that another rule reads, as a
// header's value can take the = of a query parameter, so that what is left
// reads differently. If the last reading still marks more, x is withheld
// whole, so the cap bounds the time and fails closed.
//
// A known value that holds a quote can make one reading take the rest of x
// as quoted, and so remove it. The rules cannot tell a quote in an expanded
// value from one that opens a quoted credential, and reading it as data
// would leave that credential.
func (s scrubber) scrub(x string, withheld *bool, r ruleSet) string {
	return s.scrubWithin(x, withheld, r, maxRereads)
}

// scrubWithin is scrub with at most rereads readings of its result.
func (s scrubber) scrubWithin(x string, withheld *bool, r ruleSet, rereads int) string {
	if len(x) > maxStringBytes {
		*withheld = true
		return withheldValue
	}
	m := mask{n: len(x)}
	known := s.known != nil && s.known.mark(x, &m)
	known = s.fragments.mark(x, &m) || known
	if known {
		m.markApplied(x, r)
	}
	hit := r.mark(x, &m) || known
	settled := m.bits == nil
	for n := 0; !settled && n < rereads; n++ {
		settled = !m.markApplied(x, r)
	}
	if !settled {
		*withheld = true
		return withheldValue
	}
	*withheld = *withheld || hit
	return m.apply(x)
}

// maxRereads bounds how often scrub reads its result again. Fuzzing found no
// string that needed more than one reading.
const maxRereads = 3

// ruleSet names the rules for one kind of string. Every kind has the rules
// for assignments, labels, options and URLs.
type ruleSet int

const (
	stringRules ruleSet = iota
	// textRules add the legacy form of ENV.
	textRules
	// proxyRules read the whole string as a URL, which may have no scheme:
	// curl and other programs accept a proxy as user:password@host:port.
	proxyRules
	// envRules add the value of a credential or proxy environment entry.
	envRules
)

// mark marks what the rules remove from x, and reports whether any applied.
func (r ruleSet) mark(x string, m *mask) bool {
	hit := markAssignments(x, m)
	hit = markLabels(x, m) || hit
	hit = markQuotedLabels(x, m) || hit
	hit = markOptions(x, m) || hit
	hit = markQuotedOptions(x, m) || hit
	hit = markURLs(x, m) || hit
	switch r {
	case stringRules:
	case textRules:
		hit = markLegacyEnv(x, m) || hit
	case proxyRules:
		hit = markProxy(x, 0, m) || hit
	case envRules:
		hit = markEnvValue(x, m) || hit
	}
	return hit
}

// mask is the set of bytes of one string that redaction removes, as one bit
// for each byte. bits stays nil until a byte is marked.
type mask struct {
	n    int
	bits []uint64
	// from and to bound the last run of bytes that mark added.
	from, to int
}

// mark adds the bytes from start to end. It does not add those of the last run
// again, so the time for values that lie inside one another is linear.
func (m *mask) mark(start, end int) {
	switch {
	case start >= end:
		return
	case start < m.from || start > m.to:
		m.from = start
	case end <= m.to:
		return
	default:
		start = m.to
	}
	m.to = end
	if m.bits == nil {
		m.bits = make([]uint64, (m.n+63)/64)
	}
	for start < end {
		w, lo := start>>6, start&63
		hi := min(end-w<<6, 64)
		m.bits[w] |= ^uint64(0) >> (64 - (hi - lo)) << lo
		start = (w + 1) << 6
	}
}

// next returns the first index from i on whose byte is marked, or unmarked
// when marked is false, or n when there is none.
func (m *mask) next(i int, marked bool) int {
	if m.bits == nil {
		if marked {
			return m.n
		}
		return min(i, m.n)
	}
	for i < m.n {
		w := m.bits[i>>6]
		if !marked {
			w = ^w
		}
		if w >>= i & 63; w != 0 {
			return min(i+bits.TrailingZeros64(w), m.n)
		}
		i = (i | 63) + 1
	}
	return m.n
}

// apply returns x with each run of marked bytes replaced by withheldValue.
func (m *mask) apply(x string) string {
	if m.bits == nil {
		return x
	}
	var b strings.Builder
	b.Grow(len(x))
	for i := 0; i < len(x); {
		start := m.next(i, true)
		b.WriteString(x[i:start])
		if start == len(x) {
			break
		}
		b.WriteString(withheldValue)
		i = m.next(start, false)
	}
	return b.String()
}

// markApplied marks the bytes of x behind those that the rules mark in
// m.apply(x), and reports whether it marked any that m did not.
func (m *mask) markApplied(x string, r ruleSet) bool {
	y := m.apply(x)
	my := mask{n: len(y)}
	r.mark(y, &my)
	return m.markReplaced(x, &my)
}

// markReplaced marks the bytes of x behind those that my marks in
// m.apply(x), and reports whether it marked any that m did not. It reads m
// as apply did, and marks only bytes it has passed, so it must come before
// any other mark is added to m. It finds each run of m and of my once, so
// its time is linear in the length of x.
func (m *mask) markReplaced(x string, my *mask) bool {
	added := false
	// [k, kEnd) is the next run that my marks.
	k := my.next(0, true)
	kEnd := my.next(k, false)
	for i, j := 0, 0; i < len(x) && k < my.n; {
		run := m.next(i, true)
		// x[i:run] is y[j:end], so a byte of x is offset from its byte of
		// y by i-j.
		end := j + run - i
		for k < end {
			if lo, hi := max(k, j), min(kEnd, end); lo < hi {
				m.mark(lo+i-j, hi+i-j)
				added = true
			}
			if kEnd > end {
				break
			}
			k = my.next(kEnd, true)
			kEnd = my.next(k, false)
		}
		if run == len(x) {
			return added
		}
		j = end + len(withheldValue)
		i = m.next(run, false)
	}
	return added
}

// isCredentialName reports whether a name looks like it holds a credential.
// It matches words, not substrings, so that TOKENIZERS_PARALLELISM,
// KEYBOARD, PATH and local.sharedkeyhint do not match. A few BuildKit
// attribute names match but hold only the name of a secret, a public key or
// a flag. OTP_VERSION matches too, but the official Erlang images set it to a
// release number: withholding it would leave no RUN step on them to compare. PWD
// also matches, although a shell sets it to the working directory: withholding
// it costs only a precise comparison of that step.
func isCredentialName(name string) bool {
	switch name {
	case "secretOpt",
		"git.authheadersecret", "git.authtokensecret", "http.authheadersecret",
		"git.sig.pubkey", "git.sig.rejectexpired", "git.sig.requiresignedtag", "git.sig.ignoresignedtag",
		"http.sig.pubkey", "http.sig.signature",
		"OTP_VERSION":
		return false
	}
	for w := range words(name) {
		if isCredentialWord(w) {
			return true
		}
		if n := len(w); n > 1 && (w[n-1] == 's' || w[n-1] == 'S') && isCredentialWord(w[:n-1]) {
			return true
		}
	}
	return false
}

// isCredential reports whether a variable or an option holds a credential, by
// its name and, for the names that take public keys, its value.
func isCredential(name, value string) bool {
	switch {
	case !isCredentialName(name):
		return false
	case isPublicKeyName(name):
		return !isPublicKeyIDs(value)
	case name == "--recv-key", name == "--recv-keys":
		return !publicKeyID.MatchString(value)
	}
	return true
}

// publicKeyID matches the ID or the fingerprint of an OpenPGP key in upper case,
// as gpg prints them, or a variable that holds one.
var publicKeyID = regexp.MustCompile(`^(?:(?:0x)?(?:[0-9A-F]{8}|[0-9A-F]{16}|[0-9A-F]{32}|[0-9A-F]{40})|\$\w+|\$\{\w+\}|"\$\w+"|"\$\{\w+\}")$`)

// isPublicKeyName reports whether a variable is one that the official Python
// and PHP images set to the fingerprints of the public keys that sign their
// releases. Every RUN step on such an image has it, so to withhold it would
// leave no step there to compare.
func isPublicKeyName(name string) bool { return name == "GPG_KEY" || name == "GPG_KEYS" }

// isPublicKeyIDs reports whether s is nothing but OpenPGP fingerprints of 40
// hexadecimal digits, separated by white space. They are in upper case, as gpg
// prints them, because an access token can be 40 digits in lower case.
//
// It stops at the first byte that fits no fingerprint, because a value can hold
// many others that each run to its end.
func isPublicKeyIDs(s string) bool {
	digits, found := 0, false
	for i := range len(s) {
		switch c := s[i]; {
		case c >= '0' && c <= '9', c >= 'A' && c <= 'F':
			digits++
			if digits > 40 {
				return false
			}
		case isSpace(c) && (digits == 0 || digits == 40):
			found = found || digits == 40
			digits = 0
		default:
			return false
		}
	}
	return digits == 40 || digits == 0 && found
}

// isCredentialWord reports whether one word of a name, in any case, is a
// credential word, or ends with one that is distinctive enough to end a
// longer word, as in PGPASSWORD. A word holds only ASCII letters and digits,
// so folding ASCII case is enough, and only its last bytes can match.
func isCredentialWord(w string) bool {
	var buf [len("authorization")]byte
	tail := w[max(0, len(w)-len(buf)):]
	for i := range len(tail) {
		c := tail[i]
		if isUpper(c) {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	t := string(buf[:len(tail)])
	if len(t) == len(w) {
		switch t {
		case "key", "auth", "authorization", "cookie", "sig", "pass", "pat", "jwt", "bearer", "cred", "credential",
			"pw", "otp", "oauth":
			return true
		}
	}
	for _, suffix := range [...]string{
		"token", "secret", "password", "passwd", "passphrase", "pwd", "pgpass", "dbpass", "passcode",
		"sshpass", "keypass", "storepass", "privkey",
		"apikey", "accesskey", "secretkey", "privatekey", "sshkey", "authkey", "masterkey", "signingkey", "encryptionkey",
	} {
		if strings.HasSuffix(t, suffix) {
			return true
		}
	}
	return false
}

// words splits a name at every byte that is not an ASCII letter or digit,
// between a lower-case and an upper-case letter, before the last letter of
// an upper-case run that a lower-case letter follows, as in APIKey, and
// between letters and digits.
func words(name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		start := -1
		for i := range len(name) {
			c := name[i]
			if !isAlnum(c) {
				if start >= 0 && !yield(name[start:i]) {
					return
				}
				start = -1
				continue
			}
			if start >= 0 && wordBreak(name, i) {
				if !yield(name[start:i]) {
					return
				}
				start = i
			}
			if start < 0 {
				start = i
			}
		}
		if start >= 0 {
			yield(name[start:])
		}
	}
}

// wordBreak reports whether a word starts at name[i], given that name[i-1]
// is a letter or digit.
func wordBreak(name string, i int) bool {
	p, c := name[i-1], name[i]
	switch {
	case isDigit(p) != isDigit(c):
		return true
	case isLower(p) && isUpper(c):
		return true
	case isUpper(p) && isUpper(c) && i+1 < len(name) && isLower(name[i+1]):
		return true
	}
	return false
}

func isLower(c byte) bool { return 'a' <= c && c <= 'z' }
func isUpper(c byte) bool { return 'A' <= c && c <= 'Z' }
func isDigit(c byte) bool { return '0' <= c && c <= '9' }
func isAlnum(c byte) bool { return isLower(c) || isUpper(c) || isDigit(c) }

// isNameByte reports whether c can be part of the name before an "=", as in
// API_TOKEN=, --password= or http.header.Authorization=.
func isNameByte(c byte) bool { return isAlnum(c) || c == '_' || c == '-' || c == '.' }

// markAssignments marks the value of each NAME=VALUE in s whose name looks
// like a credential. The value ends at unquoted, unescaped white space, or
// at the end of s when a quote is not closed.
func markAssignments(s string, m *mask) bool {
	matched := false
	w := wordReader{s: s, colon: -1}
	for i := 0; i < len(s); i++ {
		if s[i] != '=' {
			continue
		}
		j := i
		for j > 0 && isNameByte(s[j-1]) {
			j--
		}
		if j == i || !isCredentialName(s[j:i]) {
			continue
		}
		end, _ := w.word(i + 1)
		if !isCredential(s[j:i], s[i+1:end]) {
			continue
		}
		matched = true
		m.mark(i+1, end)
	}
	return matched
}

// markLabels marks the value after a credential name that a colon labels,
// or an equals sign with white space before it, as in the header
// "Authorization: Bearer x", the YAML "password: x" or the INI
// "password = x". NAME=VALUE with nothing between is markAssignments', and a
// name right after :// is a URL's user name, which markURLs reads. A quoted
// value loses what is inside its quotes; one inside the quoted string that
// the label starts, as in -H "Authorization: x", ends with that string; one
// after white space runs to the end of the line, as YAML and INI values do;
// and any other ends at white space.
//
// Only a quoted value is not read for labels of its own, because one inside
// any other can have a value that ends after it.
func markLabels(s string, m *mask) bool {
	matched := false
	w := wordReader{s: s, colon: -1}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != ':' && c != '=' || strings.HasPrefix(s[i:], "://") {
			continue
		}
		k := skipBlanksBack(s, i)
		if c == '=' && k == i {
			continue
		}
		var keyQuote byte
		if k > 0 && isQuote(s[k-1]) {
			keyQuote = s[k-1]
			k--
		}
		j := k
		for j > 0 && isNameByte(s[j-1]) {
			j--
		}
		switch {
		case j == k || !isCredentialName(s[j:k]):
			continue
		case strings.HasSuffix(s[:j], "://"):
			continue
		}
		matched = true
		separator := i
		start := skipBlanks(s, i+1)
		var end int
		switch {
		case start < len(s) && isQuote(s[start]):
			end = quoteEnd(s, start)
			if end > start+1 && s[end-1] == s[start] {
				end--
			}
			start++
			i = max(i, end-1)
		case keyQuote == 0 && j > 0 && isQuote(s[j-1]):
			end = quoteEnd(s, j-1)
			if end > start && s[end-1] == s[j-1] {
				end--
			}
			i = max(i, end-1)
		case start > i+1:
			end = w.line(start)
		default:
			end, _ = w.word(start)
		}
		if isArrow(s, separator) {
			start = separator + 2
		}
		m.mark(start, end)
	}
	return matched
}

// markQuotedLabels marks the value after a credential name in the forms that
// markLabels and markAssignments do not read: a name in brackets or in escaped
// quotes, a quoted name right before an equals sign, a value in escaped quotes
// and the separator =>, as in "{\"password\":\"x\"}", user[password]=x,
// ENV "API_TOKEN"="x" and 'password' => 'x'. A quoted value ends at the quote
// that closes it. One that touches an equals sign is a word of the shell, which
// can go on after that quote. Any other ends as markLabels ends it.
//
// It is a pass of its own because its values can end inside the quoted ones that
// markLabels does not read for labels. It does not read its own quoted values
// for them either.
func markQuotedLabels(s string, m *mask) bool {
	matched := false
	w := wordReader{s: s, colon: -1}
	for i := 0; i < len(s); i++ {
		if s[i] != ':' && s[i] != '=' {
			continue
		}
		separator := i + 1
		arrow := isArrow(s, i)
		if arrow {
			separator++
		}
		name, wrapped := labelName(s, i)
		start := skipBlanks(s, separator)
		opening := skipBackslashes(s, start)
		escapes := opening - start
		quoted := opening < len(s) && isQuote(s[opening])
		if !arrow && !wrapped && (!quoted || escapes == 0) || !isCredentialName(name) {
			continue
		}
		matched = true
		var end int
		switch {
		case s[i] == '=' && start == separator:
			end, _ = w.word(start)
			if quoted && escapes > 0 {
				closing := closingQuote(s, opening, escapes)
				rest, _ := w.word(closing)
				end = max(end, rest)
				i = max(i, closing-1)
			}
		case quoted:
			start, end = opening+1, closingQuote(s, opening, escapes)
			i = max(i, end-1)
		case start > separator:
			end = w.line(start)
		default:
			end, _ = w.word(start)
		}
		m.mark(start, end)
	}
	return matched
}

// labelName returns the name before the separator at s[i], and whether it is
// written in a way that only markQuotedLabels reads.
func labelName(s string, i int) (name string, wrapped bool) {
	k := skipBlanksBack(s, i)
	if k > 0 && s[k-1] == ']' {
		k--
		wrapped = true
	}
	if k > 0 && isQuote(s[k-1]) {
		if s[i] == '=' && k == i {
			// In "--password"= db, the shell reads db as the next word.
			value := skipBlanks(s, i+1)
			wrapped = wrapped || value == i+1 || value < len(s) && isQuote(s[value])
		}
		k--
		for k > 0 && s[k-1] == '\\' {
			k--
			wrapped = true
		}
	}
	j := k
	for j > 0 && isNameByte(s[j-1]) {
		j--
	}
	return s[j:k], wrapped
}

// isArrow reports whether the separator => is at s[i], as PHP and Ruby write
// it.
func isArrow(s string, i int) bool { return strings.HasPrefix(s[i:], "=>") }

func skipBlanks(s string, i int) int {
	for i < len(s) && isBlank(s[i]) {
		i++
	}
	return i
}

func skipBlanksBack(s string, i int) int {
	for i > 0 && isBlank(s[i-1]) {
		i--
	}
	return i
}

func isBlank(c byte) bool { return c == ' ' || c == '\t' }

// markOptions marks the value of a command-line option that takes a
// credential, as credentialOption tells, when white space separates them, or
// when an equals sign does and the value is user:password. The option can come
// right after a quote, as in sh -c "--password x". A value that starts with - is
// the next option, so the option took none. The value is read for options too,
// because its quotes and escapes can be another program's.
func markOptions(s string, m *mask) bool {
	matched := false
	w := wordReader{s: s, colon: -1}
	quotes := quoteReader{s: s}
	for i := 0; i < len(s); i++ {
		quoted := i > 0 && isQuote(s[i-1])
		if s[i] != '-' || i > 0 && !quoted && !isSpace(s[i-1]) {
			continue
		}
		option := i
		for i+1 < len(s) && isNameByte(s[i+1]) {
			i++
		}
		if harmless, password := readHarmlessU(s, option, &quotes); harmless {
			continue
		} else if password > 0 {
			end, _ := w.word(password)
			m.mark(option+len("-u):"), end)
			matched = true
			continue
		}
		if option+2 < len(s) && (s[option+1] == 'u' || s[option+1] == 'U') && !isSpace(s[option+2]) {
			// curl also takes -uuser:password, with no space.
			if end, hasColon := w.word(option); hasColon && (!quoted || colonInQuotes(s[option:], s[option-1])) {
				w.markUserPassword(option+2, end, m)
				matched = true
				continue
			}
		}
		whole, afterColon := credentialOption(s[option : i+1])
		if afterColon && strings.HasPrefix(s[option:], "--") && strings.HasPrefix(s[i+1:], "=") && (!quoted || colonInQuotes(s[option:], s[option-1])) {
			matched = w.markValue(i+2, s[option:i+1], m) || matched
			continue
		}
		start := skipSpace(s, i+1)
		if !whole && !afterColon || start == i+1 || start == len(s) || s[start] == '-' {
			continue
		}
		if afterColon && i > option+1 && s[option+1] != '-' && endsLine(s, i+1) {
			// Tools other than curl have such options, as in sort -nu.
			continue
		}
		matched = w.markValue(start, s[option:i+1], m) || matched
	}
	return matched
}

// readHarmlessU reports whether the option at s[i] is the -u of a command that
// takes no user: that of date before a format, as in date -u +%H:%M, or that of
// id in $(id -u):$(id -g). Only these exact forms are harmless, because other
// text around them can be a credential. When text follows $(id -g), as in
// curl -u $(id -u):$(id -g)password, password is the index where that starts.
func readHarmlessU(s string, i int, quotes *quoteReader) (harmless bool, password int) {
	if start := i - len("$(id "); strings.HasSuffix(s[:i], "$(id ") {
		const ids = "-u):$(id -g)"
		if !strings.HasPrefix(s[i:], ids) {
			return false, 0
		}
		end := i + len(ids)
		if quotes.standsAlone(start, end) {
			return true, 0
		}
		return false, end
	}
	before := s[:skipBlanksBack(s, i)]
	command, ok := strings.CutSuffix(before, "date")
	if !ok || len(before) == i {
		return false, 0
	}
	format := dateFormat.FindString(s[i:])
	if format == "" {
		return false, 0
	}
	end := i + len(format)
	command = command[:skipBlanksBack(command, len(command))]
	for _, substitution := range [...][2]string{{"$(", ")"}, {"`", "`"}} {
		if outside, inside := strings.CutSuffix(command, substitution[0]); inside {
			return strings.HasPrefix(s[end:], substitution[1]) && quotes.standsAlone(len(outside), end+1), 0
		}
	}
	starts := command == "" || command == "RUN" || strings.IndexByte("\r\n;&|", command[len(command)-1]) >= 0
	return starts && endsCommand(s[end:]), 0
}

// dateFormat matches the -u option of date and a format after it that holds only
// conversions and separators, so that it has no room for a password.
var dateFormat = regexp.MustCompile(`^-u[ \t]+(?:\+` + dateParts + `+|\+"(?:` + dateParts + `| )+"|\+'(?:` + dateParts + `| )+'|"\+(?:` + dateParts + `| )+"|'\+(?:` + dateParts + `| )+')`)

const dateParts = `(?:%[-_0^#]?[A-Za-z%]|[-_/.:TZ])`

// endsCommand reports whether nothing touches the command before s but a
// semicolon.
func endsCommand(s string) bool {
	s = strings.TrimPrefix(s, ";")
	return s == "" || isSpace(s[0])
}

// quoteReader tells whether a command substitution in s is a word of its own,
// perhaps in quotes. Text after a quote that closes the string before the
// command, as in ""$(id -u):$(id -g)" password", is still part of the word.
//
// Only a shell parser can tell what a quote does when others come before it, so
// the quotes around a command count only when there are none but those of
// commands that it has accepted. Nor do they count after an expansion such as
// ${NAME:-, where white space does not end the word.
type quoteReader struct {
	s string
	// next is where to look for other quotes and expansions from, and found
	// whether there was one before it.
	next  int
	found bool
}

// openExpansion matches the start of any expansion but a plain ${NAME}.
var openExpansion = regexp.MustCompile(`\$\{\w*(?:[^\w}]|$)`)

// standsAlone reports whether the command s[start:end] is surely a word of its
// own. Each start must be after the one before it.
func (q *quoteReader) standsAlone(start, end int) bool {
	rest := q.s[end:]
	if start == 0 || !isQuote(q.s[start-1]) {
		return endsCommand(rest)
	}
	opening := start - 1
	escaped := opening > 0 && (q.s[opening-1] == '\\' || q.s[opening-1] == '`')
	before := q.s[q.next:opening]
	q.found = q.found || escaped || strings.ContainsAny(before, `"'`) || openExpansion.MatchString(before)
	q.next = opening
	if q.found || rest == "" || rest[0] != q.s[opening] || !endsCommand(rest[1:]) {
		return false
	}
	q.next = end + 1
	return true
}

// colonInQuotes reports whether s, which follows quote, has a colon before the
// next one or right after it. A later one can be in another argument.
func colonInQuotes(s string, quote byte) bool {
	i := strings.IndexAny(s, ":"+string(rune(quote)))
	return i >= 0 && (s[i] == ':' || i+1 < len(s) && s[i+1] == ':')
}

// maxQuoteEscapes is how many backslashes a quote has after three levels of
// strings inside strings.
const maxQuoteEscapes = 7

// markQuotedOptions marks the value of a credential option that is a quoted
// string of its own, in a list, as in RUN ["mysql", "--password", "x"], or in a
// command, as in mysql "--password" x. The quotes can be escaped, as they are
// in a string inside another. args does the same for the arguments in a step
// definition.
//
// A quoted value ends no later than the next one whose quote is of the same
// kind and as deeply escaped, so the time is linear.
func markQuotedOptions(s string, m *mask) bool {
	matched := false
	w := wordReader{s: s, colon: -1}
	for i := 0; i+1 < len(s); i++ {
		dash := strings.IndexByte(s[i+1:], '-')
		if dash < 0 {
			break
		}
		i += dash
		if !isQuote(s[i]) {
			continue
		}
		quote, option := s[i], i+1
		for i+1 < len(s) && isNameByte(s[i+1]) {
			i++
		}
		closing := skipBackslashes(s, i+1)
		if closing == len(s) || s[closing] != quote {
			continue
		}
		whole, afterColon := credentialOption(s[option : i+1])
		start, listed := skipSeparator(s, closing+1)
		if !whole && !afterColon || start == len(s) {
			continue
		}
		if start == closing+1 {
			// The shell joins what touches the quotes to the option.
			switch {
			case s[start] == '=':
				matched = w.markValue(start+1, s[option:i+1], m) || matched
			case i == option+1:
				matched = w.markValue(start, s[option:i+1], m) || matched
			}
			continue
		}
		opening := start
		if listed {
			// Python has string prefixes, as in b"x".
			for opening < len(s) && opening < start+2 && (isLower(s[opening]) || isUpper(s[opening])) {
				opening++
			}
		}
		escapes := skipBackslashes(s, opening) - opening
		opening += escapes
		quoted := opening < len(s) && isQuote(s[opening])
		switch {
		case quoted && strings.HasPrefix(s[opening+1:], "-"):
			continue
		case quoted && escapes > maxQuoteEscapes:
			m.mark(opening+1, len(s))
			return true
		case quoted && (listed || escapes > 0):
			end := closingQuote(s, opening, escapes)
			start = opening + 1
			// Without its closing quote, the value can hold anything.
			if !whole && end < len(s) {
				colon := strings.IndexByte(s[start:end], ':')
				if colon < 0 {
					continue
				}
				start += colon + 1
			}
			if start == end || whole && !isCredential(s[option:i+1], s[start:end]) {
				continue
			}
			m.mark(start, end)
		case listed || strings.IndexByte("-&|;()<>", s[start]) >= 0:
			// A variable of a program, or an operator of the shell.
			continue
		default:
			matched = w.markValue(start, s[option:i+1], m) || matched
			continue
		}
		matched = true
	}
	return matched
}

func skipBackslashes(s string, i int) int {
	for i < len(s) && s[i] == '\\' {
		i++
	}
	return i
}

// skipSeparator skips white space, line continuations and at most one comma
// from s[i], and reports whether there was a comma.
func skipSeparator(s string, i int) (end int, comma bool) {
	i = skipSpace(s, i)
	if i < len(s) && s[i] == ',' {
		return skipSpace(s, i+1), true
	}
	return i, false
}

// closingQuote returns the end of the string that the quote at s[i] opens,
// before the quote that closes it and its backslashes, or len(s) when none
// does. A quote inside the string has more backslashes than the escapes before
// the opening one, or an odd number when that has none.
func closingQuote(s string, i, escapes int) int {
	quote, run := s[i], 0
	for i++; i < len(s); i++ {
		switch {
		case s[i] == '\\':
			run++
			continue
		case s[i] != quote:
		case escapes == 0 && run%2 == 0:
			return i
		case escapes > 0 && run <= escapes:
			return i - run
		}
		run = 0
	}
	return len(s)
}

// wordReader finds the ends of the words of s that start at any index, as
// valueEnd does. Words that start inside one another can each run to the end
// of s, as when every one opens a quote, so once it has read more than s holds
// it finds every end in one pass instead. Its time is then linear in s.
type wordReader struct {
	s    string
	read int
	// ends holds the end of the word at each index, once it is needed.
	ends []int
	// colon is the first colon at or after the start of the last word, or
	// len(s).
	colon int
	// lineEnd is the end of the last line that line found.
	lineEnd int

	// usersRead and users are read and ends for userEnd, and marked holds the
	// ends whose words markUserPassword has marked.
	usersRead int
	users     []userEnd
	marked    map[userEnd]bool
}

// word returns the end of the word that starts at s[start], and whether it
// holds a colon. Each start must be at or after the one before it.
func (w *wordReader) word(start int) (end int, hasColon bool) {
	if w.colon < start {
		w.colon = len(w.s)
		if n := strings.IndexByte(w.s[start:], ':'); n >= 0 {
			w.colon = start + n
		}
	}
	switch {
	case start == len(w.s):
		end = start
	case w.ends != nil:
		end = w.ends[start]
	case w.read > len(w.s):
		w.ends = wordEnds(w.s)
		end = w.ends[start]
	default:
		end = valueEnd(w.s, start)
		w.read += end - start
	}
	return end, w.colon < end
}

// line returns the end of the line that s[start] is on. Each start must be at or
// after the one before it.
func (w *wordReader) line(start int) int {
	if w.lineEnd < start {
		w.lineEnd = start
		for w.lineEnd < len(w.s) && w.s[w.lineEnd] != '\n' && w.s[w.lineEnd] != '\r' {
			w.lineEnd++
		}
	}
	return w.lineEnd
}

// wordEnds returns valueEnd(s, i) for every index i of s. It reads s from its
// end, and keeps where the word ends from the next two indexes on when they
// are outside quotes, inside single quotes and inside double quotes.
func wordEnds(s string) []int {
	n := len(s)
	ends := make([]int, len(s))
	bare, single, double := [2]int{n, n}, [2]int{n, n}, [2]int{n, n}
	for i := len(s) - 1; i >= 0; i-- {
		b, q, d := bare[0], single[0], double[0]
		switch s[i] {
		case '\\', '`':
			if s[i] == '\\' {
				b, d = bare[1], double[1]
			}
			if next := i + continuationAt(s, i); next == n {
				b = n
			} else if next > i {
				b = ends[next]
			}
		case '\'':
			b, q = single[0], bare[0]
		case '"':
			b, d = double[0], bare[0]
		case ' ', '\t', '\n', '\r':
			b = i
		}
		ends[i] = b
		bare, single, double = [2]int{b, bare[0]}, [2]int{q, single[0]}, [2]int{d, double[0]}
	}
	return ends
}

// markValue marks the word that starts at s[start], or only the password in it,
// as credentialOption tells for the option before it. It reports whether there
// was one. Each start must be at or after the one before it.
func (w *wordReader) markValue(start int, option string, m *mask) bool {
	if start == len(w.s) {
		return false
	}
	whole, _ := credentialOption(option)
	end, hasColon := w.word(start)
	switch {
	case whole && !isCredential(option, w.s[start:end]):
		return false
	case whole:
		m.mark(start, end)
		return start < end
	case hasColon:
		w.markUserPassword(start, end, m)
	}
	return hasColon
}

// markUserPassword marks the password in the user:password word
// s[start:end], read as a shell reads it: everything after the first colon
// that no backslash escapes. When that colon is inside quotes, their closing
// quote stays, so that what is left reads as it did. The whole word goes
// when there is no such colon, when the quotes do not close, and when white
// space comes before the colon, because a user name with white space is
// likelier to be quotes that took in more of the command. It also goes when a
// backtick ends a line before the colon, because the backtick can close a
// command substitution as well as continue the line.
func (w *wordReader) markUserPassword(start, end int, m *mask) {
	at := w.userEnd(start)
	if w.marked[at] {
		// A word that starts inside another and stops at the same place ends
		// with it too.
		return
	}
	if w.marked == nil {
		w.marked = map[userEnd]bool{}
	}
	w.marked[at] = true
	if at.index >= end || w.s[at.index] != ':' || endsLineWithBacktick(w.s[start:at.index]) {
		m.mark(start, end)
		return
	}
	password := at.index + 1
	if at.quote == 0 {
		m.mark(password, end)
		return
	}
	closing := password
	for closing < end && w.s[closing] != at.quote {
		if w.s[closing] == '\\' && at.quote == '"' {
			closing++
		}
		closing++
	}
	if closing >= end {
		m.mark(start, end)
		return
	}
	m.mark(password, closing)
	m.mark(closing+1, end)
}

func endsLineWithBacktick(s string) bool {
	return strings.Contains(s, "`\n") || strings.Contains(s, "`\r\n")
}

// userEnd is where the user name of a user:password word ends: at a colon or
// white space that no backslash escapes, or at the end of the string.
type userEnd struct {
	index int
	// quote is the quote that is open there, or 0.
	quote byte
}

// userEnd returns the end of the user name that starts at s[start]. Like word,
// it finds every end in one pass once it has read more than s holds.
func (w *wordReader) userEnd(start int) userEnd {
	if w.users != nil {
		return w.users[start]
	}
	if w.usersRead > len(w.s) {
		w.users = userEnds(w.s)
		return w.users[start]
	}
	var quote byte
	i := start
	for i < len(w.s) && w.s[i] != ':' && !isSpace(w.s[i]) {
		switch c := w.s[i]; {
		case quote == 0 && continuationAt(w.s, i) > 0:
			i += continuationAt(w.s, i) - 1
		case c == '\\' && quote != '\'':
			i++
		case quote == 0 && isQuote(c):
			quote = c
		case c == quote:
			quote = 0
		}
		i++
	}
	w.usersRead += i - start
	return userEnd{min(i, len(w.s)), quote}
}

// userEnds returns the end of the user name for every index of s. It reads s
// from its end, as wordEnds does.
func userEnds(s string) []userEnd {
	n := len(s)
	ends := make([]userEnd, n)
	type next [2]userEnd
	bare, single, double := next{{n, 0}, {n, 0}}, next{{n, '\''}, {n, '\''}}, next{{n, '"'}, {n, '"'}}
	for i := n - 1; i >= 0; i-- {
		b, q, d := bare[0], single[0], double[0]
		switch c := s[i]; {
		case c == '\\', c == '`':
			if c == '\\' {
				b, d = bare[1], double[1]
			}
			if next := i + continuationAt(s, i); next == n {
				b = userEnd{n, 0}
			} else if next > i {
				b = ends[next]
			}
		case c == ':' || isSpace(c):
			b, q, d = userEnd{i, 0}, userEnd{i, '\''}, userEnd{i, '"'}
		case c == '\'':
			b, q = single[0], bare[0]
		case c == '"':
			b, d = double[0], bare[0]
		}
		ends[i] = b
		bare, single, double = next{b, bare[0]}, next{q, single[0]}, next{d, double[0]}
	}
	return ends
}

// credentialOption reports how an option takes a credential as its value:
// whole, after an option whose name looks like a credential, as in
// --password x, or after the colon, as curl and wget take user:password
// after -u and --user, and curl takes a proxy's after -U and --proxy-user.
// Other short options can come before the u, as in curl -fsSLu.
func credentialOption(option string) (whole, afterColon bool) {
	switch option {
	case "--user", "--proxy-user":
		return false, true
	}
	name, ok := strings.CutPrefix(option, "--")
	if !ok {
		return false, isShortUserOption(option)
	}
	for i := range len(name) {
		if !isNameByte(name[i]) {
			return false, false
		}
	}
	return isCredentialName(option), false
}

// isShortUserOption reports whether option is -u or -U, perhaps after other
// short options of curl. Only those that take no value can come before it: the
// rest of any other, as in the -eu of a shell, is its value. They are the
// ARG_NONE and ARG_BOOL options in curl's src/tool_getparam.c.
func isShortUserOption(option string) bool {
	letters, ok := strings.CutPrefix(option, "-")
	if !ok || letters == "" || strings.IndexByte("uU", letters[len(letters)-1]) < 0 {
		return false
	}
	return strings.Trim(letters[:len(letters)-1], "012346BGIJLMNORSVZafgijklnpqsv") == ""
}

func isQuote(c byte) bool { return c == '"' || c == '\'' }

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func valueEnd(s string, i int) int {
	for i < len(s) {
		switch c := s[i]; c {
		case '\\', '`':
			n := continuationAt(s, i)
			if n == 0 && c == '\\' {
				n = 2
			}
			i += max(n, 1)
		case '"', '\'':
			i = quoteEnd(s, i)
		case ' ', '\t', '\n', '\r':
			return i
		default:
			i++
		}
	}
	return len(s)
}

// quoteEnd returns the index after the quote that closes the one at s[i],
// or len(s) when it is not closed.
func quoteEnd(s string, i int) int {
	q := s[i]
	for i++; i < len(s); i++ {
		switch {
		case s[i] == '\\' && q == '"':
			i++
		case s[i] == q:
			return i + 1
		}
	}
	return len(s)
}

// markLegacyEnv marks the value of an ENV instruction in the legacy form
// ENV NAME VALUE, where the value is the rest of the instruction.
func markLegacyEnv(s string, m *mask) bool {
	word, i := nextWord(s, skipSpace(s, 0))
	if strings.EqualFold(word, "ONBUILD") {
		word, i = nextWord(s, skipSpace(s, i))
	}
	if !strings.EqualFold(word, "ENV") {
		return false
	}
	name, i := nextWord(s, skipSpace(s, i))
	i = skipSpace(s, i)
	if name == "" || strings.Contains(name, "=") || !isCredential(name, s[i:]) {
		return false
	}
	m.mark(i, len(s))
	return true
}

// markEnvValue marks the whole value of an environment entry NAME=VALUE
// whose name looks like a credential, and marks the value of a proxy
// setting as markProxy does.
func markEnvValue(s string, m *mask) bool {
	name, value, hasValue := strings.Cut(s, "=")
	switch {
	case isCredential(name, value):
		m.mark(len(name)+1, len(s))
		return true
	case isProxyName(name) && hasValue:
		return markProxy(s, len(name)+1, m)
	}
	return false
}

// markProxy marks the user information and query values of the proxy
// setting s[pos:], which is the rest of s. curl accepts a setting with no
// scheme, as user:password@host:port, and rejects a scheme that is not a
// proxy's, so a setting that starts with another is read as user
// information from its start: that removes it whether the setting had such
// a scheme or a password that starts with //.
func markProxy(s string, pos int, m *mask) bool {
	if n := strings.Index(s[pos:], "://"); n > 0 && isProxyScheme(s[pos:pos+n]) {
		pos += n + len("://")
	}
	_, hit := markURL(s, pos, proxyURL, lastAt(s, pos, len(s)), m)
	return hit
}

// skipSpace skips white space and line continuations from s[i].
func skipSpace(s string, i int) int {
	for i < len(s) {
		switch {
		case s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n':
			i++
		case continuationAt(s, i) > 0:
			i += continuationAt(s, i)
		default:
			return i
		}
	}
	return i
}

// endsLine reports whether only white space comes between s[i] and the end of a
// line that is not continued.
func endsLine(s string, i int) bool {
	i = skipBlanks(s, i)
	return i < len(s) && (s[i] == '\n' || s[i] == '\r')
}

func nextWord(s string, i int) (string, int) {
	j := i
	for j < len(s) && s[j] != ' ' && s[j] != '\t' && s[j] != '\r' && s[j] != '\n' && continuationAt(s, j) == 0 {
		j++
	}
	return s[i:j], j
}

// continuationAt returns the length of a line continuation at s[i], or 0 when
// there is none: a line break after a backslash, or after a backtick, which a
// Dockerfile's escape directive and PowerShell use instead.
func continuationAt(s string, i int) int {
	switch {
	case s[i] != '\\' && s[i] != '`':
		return 0
	case strings.HasPrefix(s[i+1:], "\n"):
		return 2
	case strings.HasPrefix(s[i+1:], "\r\n"):
		return 3
	}
	return 0
}

// markURLs marks the user information and every query value of each URL in
// s. It finds URLs by "://" and never parses them, so it cannot fail. A URL
// ends at white space, a quote or an angle bracket, or where the scheme of
// another URL starts. Image references keep the part before "@", because
// there it is a name followed by a digest.
func markURLs(s string, m *mask) bool {
	matched := false
	// at is the last @ before stretchEnd, the next white space or control
	// byte from pos, or -1. It is found once for each stretch, however many
	// URLs the stretch holds, so the time stays linear.
	stretchEnd, at := 0, -1
	for pos := 0; ; {
		n := strings.Index(s[pos:], "://")
		if n < 0 {
			return matched
		}
		schemeEnd := pos + n
		schemeStart := schemeEnd
		for schemeStart > pos && isSchemeByte(s[schemeStart-1]) {
			schemeStart--
		}
		kind := anyURL
		if scheme := s[schemeStart:schemeEnd]; strings.EqualFold(scheme, "docker-image") || strings.EqualFold(scheme, "oci-layout") {
			kind = imageURL
		}
		start := schemeEnd + len("://")
		if start >= stretchEnd {
			stretchEnd = start
			for stretchEnd < len(s) && s[stretchEnd] > ' ' && s[stretchEnd] != 0x7f {
				stretchEnd++
			}
			at = lastAt(s, start, stretchEnd)
		}
		var hit bool
		pos, hit = markURL(s, start, kind, at, m)
		matched = hit || matched
	}
}

// urlKind says where markURL ends the user information of a URL.
type urlKind int

const (
	// anyURL's user information is what comes before the last @ in its
	// authority, which ends at the first /, ?, # or byte that ends a URL.
	// A password or token can hold any of those raw, as curl sends it, and
	// end the authority early, so the user information runs to the last @
	// before white space unless the URL has no password and its host is a
	// name with a dot or an IP address, with no port. That is the only
	// common URL with an @ in its path, as in
	// git+https://github.com/org/repo.git@v1: among Dockerfiles in
	// Sourcegraph's public index, it held 3,899 lines with a later @, where
	// an authority with a port held 3 and one with no dot held none.
	anyURL urlKind = iota
	// imageURL has no user information: before its @ is a name, and after
	// it a digest.
	imageURL
	// proxyURL's user information runs to the last @ in the setting: a
	// proxy setting has no path, apart from the socket path that curl
	// takes for a SOCKS proxy, so an @ in it is in the user information.
	proxyURL
)

// markURL marks the user information and query values of the URL whose
// authority starts at s[pos], and returns the index where the URL ends.
// last is the index of the last @ that its user information can run to, or
// -1.
func markURL(s string, pos int, kind urlKind, last int, m *mask) (int, bool) {
	matched := false
	end := scanURL(s, pos, "/?#")
	at := strings.LastIndexByte(s[pos:end], '@')
	switch kind {
	case anyURL:
		if last > pos+at && readsOn(s, pos, end, at) {
			at = last - pos
		}
	case imageURL:
		at = -1
	case proxyURL:
		if last >= pos {
			at = last - pos
		}
	}
	if at >= 0 {
		end = scanURL(s, pos+at+1, "/?#")
	}
	if at > 0 {
		m.mark(pos, pos+at)
		matched = true
	}
	pos = scanURL(s, end, "?#")
	if pos < len(s) && s[pos] == '?' {
		end = scanURL(s, pos+1, "#")
		matched = markQuery(s[:end], pos+1, m) || matched
		pos = end
	}
	if pos < len(s) && s[pos] == '#' {
		pos = scanURL(s, pos+1, "")
	}
	return pos, matched
}

// scanURL returns the index of the first byte from s[i] that ends a URL or
// is one of stops. When another URL starts, it returns the start of that
// URL's scheme, so the next URL is redacted on its own.
func scanURL(s string, i int, stops string) int {
	from := i
	for ; i < len(s); i++ {
		switch c := s[i]; {
		case endsURL(c):
			return i
		case (c == '/' || c == '?' || c == '#') && strings.IndexByte(stops, c) >= 0:
			return i
		}
		if s[i] == ':' && strings.HasPrefix(s[i:], "://") {
			for i > from && isSchemeByte(s[i-1]) {
				i--
			}
			return i
		}
	}
	return i
}

// readsOn reports whether the user information of the URL whose authority,
// as URL parsers read it, is s[pos:end] can run on to a later @: when the
// part before the authority's last @, at, holds a password, when the host
// after it is not one that keepsPath, as when an email address is the user
// name and a raw / ends its password, or when the authority is empty because
// another scheme starts it, as a password that starts with // makes it.
func readsOn(s string, pos, end, at int) bool {
	host := s[pos:end]
	switch {
	case at >= 0:
		if strings.IndexByte(s[pos:pos+at], ':') >= 0 {
			return true
		}
		host = s[pos+at+1 : end]
	case end == pos:
		return schemeAt(s, pos)
	}
	return !keepsPath(host)
}

// schemeAt reports whether a scheme and :// start s[i:].
func schemeAt(s string, i int) bool {
	j := i
	for j < len(s) && isSchemeByte(s[j]) {
		j++
	}
	return j > i && strings.HasPrefix(s[j:], "://")
}

// lastAt returns the index of the last @ in s[i:j], or -1.
func lastAt(s string, i, j int) int {
	if k := strings.LastIndexByte(s[i:j], '@'); k >= 0 {
		return i + k
	}
	return -1
}

// endsURL reports whether c ends a URL: white space, a control byte, a quote
// or an angle bracket.
func endsURL(c byte) bool {
	return c <= ' ' || c == 0x7f || c == '"' || c == '\'' || c == '<' || c == '>' || c == '`'
}

func isSchemeByte(c byte) bool { return isAlnum(c) || c == '+' || c == '-' || c == '.' }

// isProxyScheme reports whether s, in any ASCII case, is a scheme that curl
// or Go's net/http takes for a proxy.
func isProxyScheme(s string) bool {
	for _, scheme := range [...]string{"http", "https", "socks4", "socks4a", "socks5", "socks5h"} {
		// Equal lengths keep the match to ASCII.
		if len(s) == len(scheme) && strings.EqualFold(s, scheme) {
			return true
		}
	}
	return false
}

// keepsPath reports whether a host is a name with a dot, an IPv4 address or
// an IPv6 literal, with no port.
func keepsPath(a string) bool {
	if strings.HasPrefix(a, "[") {
		return strings.IndexByte(a, ']') == len(a)-1
	}
	dot := false
	for i := range len(a) {
		switch c := a[i]; {
		case c == '.':
			dot = true
		case isAlnum(c) || c == '-':
		default:
			return false
		}
	}
	return dot
}

// markQuery marks each value of the query s[start:], and reports whether it
// marked any. A parameter with no "=" counts as a value.
func markQuery(s string, start int, m *mask) bool {
	matched := false
	for start <= len(s) {
		end := len(s)
		if n := strings.IndexByte(s[start:], '&'); n >= 0 {
			end = start + n
		}
		value := start
		if eq := strings.IndexByte(s[start:end], '='); eq >= 0 {
			value += eq + 1
		}
		if value < end {
			m.mark(value, end)
			matched = true
		}
		start = end + 1
	}
	return matched
}
