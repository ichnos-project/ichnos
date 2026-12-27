package compare

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

func snapshotOf(platforms ...snapshot.Platform) *snapshot.Snapshot {
	return &snapshot.Snapshot{FingerprintVersion: snapshot.FingerprintVersion, Platforms: platforms}
}

func platformOf(name string, steps ...snapshot.Step) snapshot.Platform {
	return snapshot.Platform{Platform: name, Steps: steps}
}

func TestBuildsPlatforms(t *testing.T) {
	one := func(names ...string) *snapshot.Snapshot {
		s := snapshotOf()
		for _, n := range names {
			s.Platforms = append(s.Platforms, platformOf(n, step("RUN a")))
		}
		return s
	}
	otherVersion := one("a")
	otherVersion.FingerprintVersion++
	// withheld is a build in which redaction changed the first n names.
	withheld := func(n int, names ...string) *snapshot.Snapshot {
		s := one(names...)
		for i := range n {
			s.Platforms[i].Withheld = true
		}
		return s
	}
	base := func(name string) report.NotCompared {
		return report.NotCompared{Platform: name, Reason: report.ReasonOnlyInBase}
	}
	pr := func(name string) report.NotCompared {
		return report.NotCompared{Platform: name, Reason: report.ReasonOnlyInPR}
	}
	hidden := func(name string) report.NotCompared {
		return report.NotCompared{Platform: name, Reason: report.ReasonNameWithheld}
	}
	tests := []struct {
		name        string
		base, pr    *snapshot.Snapshot
		status      report.Status
		pairs       [][2]int
		notCompared []report.NotCompared
	}{
		{name: "same platform", base: one("a"), pr: one("a"), status: report.StatusCompared, pairs: [][2]int{{0, 0}}},
		{name: "no base steps", base: one(), pr: one("a"), status: report.StatusBaseNoSteps},
		{name: "no pull request steps", base: one("a"), pr: one(), status: report.StatusPRNoSteps},
		{name: "no steps in either", base: one(), pr: one(), status: report.StatusBaseNoSteps},
		{name: "platform without steps", base: snapshotOf(platformOf("a")), pr: one("a"), status: report.StatusBaseNoSteps},
		{name: "other fingerprint version", base: otherVersion, pr: one("a"), status: report.StatusFingerprintVersions},
		{name: "no common platform", base: one("b"), pr: one("a"), status: report.StatusNoCommonPlatform, notCompared: []report.NotCompared{pr("a"), base("b")}},
		{
			name: "some common platforms", base: one("a", "b", "d"), pr: one("b", "c", "d", "e"),
			status: report.StatusCompared, pairs: [][2]int{{1, 0}, {2, 2}}, notCompared: []report.NotCompared{base("a"), pr("c"), pr("e")},
		},
		{
			name: "one common platform without steps", base: snapshotOf(platformOf("a"), platformOf("b", step("RUN a"))), pr: one("a", "b"),
			status: report.StatusCompared, pairs: [][2]int{{1, 1}}, notCompared: []report.NotCompared{pr("a")},
		},
		{
			name: "withheld name in both", base: withheld(1, "***", "b"), pr: withheld(1, "***", "b"),
			status: report.StatusCompared, pairs: [][2]int{{1, 1}}, notCompared: []report.NotCompared{hidden("***")},
		},
		{
			name: "withheld name in the base build", base: withheld(1, "***", "b"), pr: one("a", "b"),
			status: report.StatusCompared, pairs: [][2]int{{1, 1}}, notCompared: []report.NotCompared{hidden("***"), hidden("a")},
		},
		{
			name: "withheld name in the pull request's build", base: one("a", "b"), pr: withheld(1, "***", "b"),
			status: report.StatusCompared, pairs: [][2]int{{1, 1}}, notCompared: []report.NotCompared{hidden("***"), hidden("a")},
		},
		{
			name: "withheld name in the build with more platforms", base: withheld(1, "***", "a", "b"), pr: one("b"),
			status: report.StatusCompared, pairs: [][2]int{{2, 0}}, notCompared: []report.NotCompared{hidden("***"), base("a")},
		},
		{
			name: "equal withheld names in one build", base: withheld(3, "***", "***", "***", "b"), pr: withheld(1, "***", "b"),
			status: report.StatusCompared, pairs: [][2]int{{3, 1}}, notCompared: []report.NotCompared{hidden("***")},
		},
		{
			name: "only withheld names", base: withheld(1, "***"), pr: withheld(1, "***"),
			status: report.StatusNoCommonPlatform, notCompared: []report.NotCompared{hidden("***")},
		},
		{
			name: "platform named like a withheld one", base: withheld(1, "***", "***"), pr: one("***"),
			status: report.StatusCompared, pairs: [][2]int{{1, 0}}, notCompared: []report.NotCompared{hidden("***")},
		},
		{
			name: "one name with two reasons", base: withheld(1, "***", "***", "b"), pr: one("b"),
			status: report.StatusCompared, pairs: [][2]int{{2, 0}}, notCompared: []report.NotCompared{hidden("***"), base("***")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Builds(tt.base, tt.pr)
			if r.Status != tt.status || !slices.Equal(r.NotCompared, tt.notCompared) {
				t.Errorf("Builds() = %q without %v, want %q without %v", r.Status, r.NotCompared, tt.status, tt.notCompared)
			}
			var pairs [][2]int
			for _, p := range r.Platforms {
				pairs = append(pairs, [2]int{p.Base, p.PR})
				if len(p.Steps) != 1 || p.Steps[0].Relation != match.Same || p.Steps[0].Changes == nil {
					t.Errorf("steps = %+v, want one that is the same", p.Steps)
				}
			}
			if !slices.Equal(pairs, tt.pairs) {
				t.Errorf("platforms = %v, want %v", pairs, tt.pairs)
			}
			if r.Platforms == nil || r.NotCompared == nil {
				t.Error("a list is nil")
			}
		})
	}
}

// step is a RUN step, or the operation of its keyword, that reads the given
// steps. Tests change what differs.
func step(text string, inputs ...int) snapshot.Step {
	s := snapshot.Step{Op: snapshot.OpExec, Text: text, Inputs: inputs, Environment: -1, Lines: snapshot.Lines{Start: 1, End: 1}}
	switch keyword, _, _ := strings.Cut(text, " "); keyword {
	case "FROM":
		s.Op, s.SourceKind = snapshot.OpSource, snapshot.SourceImage
	case "COPY", "ADD":
		s.Op = snapshot.OpFile
	}
	return s
}

func source(kind snapshot.SourceKind) snapshot.Step {
	return snapshot.Step{Op: snapshot.OpSource, SourceKind: kind, Environment: -1}
}

// seal gives each step the fingerprints that it does not have yet, as the
// collector would: an ancestor fingerprint that covers the step and everything
// before it, except the paths of a context and the commit of a repository.
func seal(p *snapshot.Platform) {
	for i := range p.Steps {
		s := &p.Steps[i]
		if !s.Fingerprints.Ancestor.IsZero() {
			continue
		}
		s.WithheldAncestor = s.WithheldAncestor || s.Withheld
		h := newListHash()
		h.add([]byte(s.Op + "/" + snapshot.OpType(s.SourceKind)))
		if s.SourceKind != snapshot.SourceLocal && s.SourceKind != snapshot.SourceGit {
			h.add(s.Fingerprints.Command[:])
		}
		h.add(s.Fingerprints.Other[:])
		h.add(s.Fingerprints.Paths[:])
		if s.Environment >= 0 {
			hash := hashEnvironments(p.Environments)[s.Environment]
			h.add(hash[:])
		}
		for _, in := range s.Inputs {
			h.add(p.Steps[in].Fingerprints.Ancestor[:])
			s.WithheldAncestor = s.WithheldAncestor || p.Steps[in].WithheldAncestor
		}
		s.Fingerprints.Ancestor = snapshot.Fingerprint(h.sum())
	}
}

func budget() *Limits { l := DefaultLimits(); return &l }

func fingerprint(b byte) snapshot.Fingerprint { return snapshot.Fingerprint{b} }

func changesOf(s Step) string {
	var out []string
	for _, c := range s.Changes {
		out = append(out, strings.TrimSuffix(string(c.Kind)+":"+c.Name, ":"))
	}
	return strings.Join(out, " ")
}

// TestChangesOfAPair compares one pair, the last step of each build, after a
// base image and, where the case has one, a step without Dockerfile text.
func TestChangesOfAPair(t *testing.T) {
	type side = func(p *snapshot.Platform, s *snapshot.Step)
	command := func(_ *snapshot.Platform, s *snapshot.Step) { s.Fingerprints.Command = fingerprint(9) }
	other := func(_ *snapshot.Platform, s *snapshot.Step) { s.Fingerprints.Other = fingerprint(9) }
	paths := func(_ *snapshot.Platform, s *snapshot.Step) { s.Fingerprints.Paths = fingerprint(9) }
	withheld := func(_ *snapshot.Platform, s *snapshot.Step) { s.Withheld, s.WithheldAncestor = true, true }
	env := func(vars ...snapshot.EnvVar) side {
		return func(p *snapshot.Platform, s *snapshot.Step) {
			p.Environments, s.Environment = [][]snapshot.EnvVar{vars}, 0
		}
	}
	v := func(name string, value byte) snapshot.EnvVar {
		return snapshot.EnvVar{Name: name, Value: fingerprint(value)}
	}
	hidden := func(name string) snapshot.EnvVar { return snapshot.EnvVar{Name: name, Withheld: true} }
	all := func(sides ...side) side {
		return func(p *snapshot.Platform, s *snapshot.Step) {
			for _, f := range sides {
				f(p, s)
			}
		}
	}
	input := func(f func(s *snapshot.Step)) side {
		return func(p *snapshot.Platform, _ *snapshot.Step) { f(&p.Steps[1]) }
	}
	inputCommand := input(func(s *snapshot.Step) { s.Fingerprints.Command = fingerprint(9) })
	inputAncestor := input(func(s *snapshot.Step) { s.Fingerprints.Ancestor = fingerprint(9) })
	digest := func(b byte) side {
		return input(func(s *snapshot.Step) { s.Material = fingerprint(b) })
	}
	kind := func(k snapshot.SourceKind) side { return input(func(s *snapshot.Step) { s.SourceKind = k }) }
	noInput := func(_ *snapshot.Platform, s *snapshot.Step) { s.Inputs = s.Inputs[:1] }

	// document stands for a step that writes a file and reads nothing.
	const document = "document"

	tests := []struct {
		name string
		// text is the pull request's line, and baseText the base's when it is
		// Replaced.
		text, baseText string
		input          snapshot.SourceKind
		base, pr       side
		want           string
	}{
		{name: "nothing", text: "RUN a"},
		{name: "new text", baseText: "RUN a", text: "RUN b", pr: command, want: "instruction"},
		{name: "new text, same definition", baseText: "RUN  a", text: "RUN a"},
		{name: "new text, another field", baseText: "RUN a", text: "RUN --network=none a", pr: other, want: "instruction other-field"},
		{name: "command under the same text", text: "RUN a", pr: command, want: "other-field"},
		{name: "another field", text: "RUN a", pr: other, want: "other-field"},
		{name: "another operation", text: "RUN a", pr: func(_ *snapshot.Platform, s *snapshot.Step) { s.Op = snapshot.OpUnknown }, want: "other-field"},

		{name: "copied path", baseText: "COPY a/f .", text: "COPY b/f .", pr: paths, want: "instruction"},
		{name: "copied path under the same text", text: "COPY $DIR/f .", pr: paths, want: "other-field"},
		{name: "copied path of a withheld step", text: "COPY $DIR/f .", pr: all(withheld, paths)},
		{name: "copied path of a withheld step, new text", baseText: "COPY a/f .", text: "COPY b/f .", base: withheld, pr: paths, want: "instruction"},

		{name: "base image", text: "FROM $BASE", pr: command, want: "base-image"},
		{name: "base image and text", baseText: "FROM a", text: "FROM b", pr: command, want: "base-image"},
		{name: "stage name", baseText: "FROM a AS x", text: "FROM a AS y"},
		{name: "base image platform", text: "FROM a", pr: other, want: "base-image"},
		{name: "withheld base image", text: "FROM a", base: withheld, pr: command},

		{name: "variable value", text: "RUN a", base: env(v("A", 1), v("B", 1)), pr: env(v("A", 1), v("B", 2)), want: "environment:B"},
		{name: "variables added and removed", text: "RUN a", base: env(v("A", 1), v("B", 1)), pr: all(other, env(v("B", 1), v("C", 1))), want: "environment:A environment:C"},
		{name: "environment only in the base", text: "RUN a", base: all(other, env(v("A", 1), v("B", 1))), want: "environment:A environment:B"},
		{name: "environment only in the pull request", text: "RUN a", pr: all(other, env(v("A", 1))), want: "environment:A"},
		{name: "variables in another order", text: "RUN a", base: env(v("A", 1), v("B", 1)), pr: all(other, env(v("A", 1), v("B", 1))), want: "other-field"},
		{name: "variable value and another field", text: "RUN a", base: env(v("A", 1)), pr: all(other, env(v("A", 2))), want: "other-field environment:A"},
		{name: "new text and an added variable", baseText: "RUN a", text: "RUN b", pr: all(command, other, env(v("A", 1))), want: "instruction environment:A"},

		{name: "variable withheld in both", text: "RUN a", base: all(withheld, env(hidden("TOKEN"))), pr: all(withheld, env(hidden("TOKEN")))},
		{name: "variable withheld in the base", text: "RUN a", base: all(withheld, env(hidden("A"))), pr: env(v("A", 1))},
		{name: "variable withheld in the pull request", text: "RUN a", base: env(v("A", 1)), pr: all(withheld, env(hidden("A")))},
		{name: "withheld variable added", text: "RUN a", pr: all(withheld, other, env(hidden("TOKEN"))), want: "environment:TOKEN"},
		{name: "variable beside a withheld one", text: "RUN a", base: all(withheld, env(v("A", 1), hidden("TOKEN"))), pr: all(withheld, env(v("A", 2), hidden("TOKEN"))), want: "environment:A"},
		{name: "variable that a redacted name can be", text: "RUN a", base: all(withheld, env(hidden("x***"))), pr: all(withheld, env(v("xA", 1)))},
		{name: "variable whose name is now redacted", text: "RUN a", base: env(v("xA", 1)), pr: all(withheld, env(hidden("x***")))},

		{name: "withheld step, command", text: "RUN a", base: withheld, pr: command},
		{name: "withheld step, other", text: "RUN a", pr: all(withheld, other)},
		{name: "withheld step, new text", baseText: "RUN a", text: "RUN b", pr: all(withheld, command, other), want: "instruction"},
		{name: "withheld step, more space", baseText: "RUN  a", text: "RUN a", pr: all(withheld, command)},
		{name: "withheld base step, more space", baseText: "RUN  a", text: "RUN a", base: withheld, pr: command},
		{name: "withheld step, redacted text", baseText: "RUN a", text: "RUN ***", pr: all(withheld, command)},
		{name: "withheld base step, redacted text", baseText: "RUN ***", text: "RUN a", base: withheld, pr: command},
		{name: "asterisks that redaction did not write", baseText: "COPY a .", text: "COPY *** .", pr: command, want: "instruction"},

		{name: "build context paths", text: "COPY a .", input: snapshot.SourceLocal, pr: inputCommand},
		{name: "another build context", text: "COPY a .", input: snapshot.SourceLocal, pr: inputAncestor},
		{name: "commit", text: "COPY a .", input: snapshot.SourceGit, pr: inputCommand},
		{name: "commit, and a new COPY line", baseText: "COPY  a .", text: "COPY a .", input: snapshot.SourceGit, pr: inputCommand},
		{name: "ref in an ADD line", baseText: "ADD r.git#v1 .", text: "ADD r.git#v2 .", input: snapshot.SourceGit, pr: inputCommand, want: "instruction"},
		{name: "repository", text: "ADD $REPO .", input: snapshot.SourceGit, pr: inputAncestor, want: "remote-source"},
		{name: "URL", baseText: "ADD http://a/1/x .", text: "ADD http://a/2/x .", input: snapshot.SourceHTTP, pr: inputCommand, want: "instruction remote-source"},
		{name: "URL under the same text", text: "ADD $URL .", input: snapshot.SourceHTTP, pr: inputCommand, want: "remote-source"},
		{name: "another file", text: "ADD http://a/x .", input: snapshot.SourceHTTP, base: digest(1), pr: digest(2), want: "remote-source"},
		{name: "the same file", text: "ADD http://a/x .", input: snapshot.SourceHTTP, base: digest(1), pr: digest(1)},
		{name: "a file unknown in the base", text: "ADD http://a/x .", input: snapshot.SourceHTTP, pr: digest(1)},
		{name: "a file unknown in the pull request", text: "ADD http://a/x .", input: snapshot.SourceHTTP, base: digest(1)},
		{name: "another commit", text: "COPY a .", input: snapshot.SourceGit, base: digest(1), pr: digest(2)},
		{name: "a repository for a build context", text: "COPY a .", input: snapshot.SourceLocal, pr: kind(snapshot.SourceGit), want: "remote-source"},
		{name: "a build context for a repository", text: "COPY a .", input: snapshot.SourceGit, pr: kind(snapshot.SourceLocal), want: "remote-source"},
		{name: "an image for a build context", text: "COPY --from=a b .", input: snapshot.SourceLocal, pr: kind(snapshot.SourceImage), want: "base-image"},
		{name: "a repository for a build context, and a new line", baseText: "COPY a .", text: "COPY b .", input: snapshot.SourceLocal, pr: kind(snapshot.SourceGit), want: "instruction remote-source"},
		{name: "a repository for a build context, and more space", baseText: "COPY  a .", text: "COPY a .", input: snapshot.SourceLocal, pr: kind(snapshot.SourceGit), want: "remote-source"},
		{name: "image that COPY reads", text: "COPY --from=img a .", input: snapshot.SourceImage, pr: inputCommand, want: "base-image"},
		{name: "image that COPY reads, and its own field", text: "COPY --from=img a .", input: snapshot.SourceImage, pr: all(inputCommand, command), want: "other-field base-image"},
		{name: "withheld input", text: "ADD $URL .", input: snapshot.SourceHTTP, base: input(func(s *snapshot.Step) { s.Withheld = true }), pr: inputCommand},
		{name: "context gone", text: "COPY a .", input: snapshot.SourceLocal, pr: noInput},
		{name: "context added", text: "COPY a .", input: snapshot.SourceLocal, base: noInput},
		{name: "repository gone", text: "COPY a .", input: snapshot.SourceGit, pr: noInput, want: "remote-source"},
		{name: "repository added", text: "COPY a .", input: snapshot.SourceGit, base: noInput, want: "remote-source"},
		{name: "here-document under the same text", text: "COPY <<EOF /a", input: document, pr: inputCommand, want: "other-field"},
		{name: "here-document", baseText: "COPY <<EOF /a\nx\nEOF", text: "COPY <<EOF /a\ny\nEOF", input: document, pr: inputCommand, want: "instruction"},
		{name: "image gone", text: "COPY a .", input: snapshot.SourceImage, pr: noInput, want: "base-image"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			relation := match.Same
			if tt.baseText == "" {
				tt.baseText = tt.text
			} else {
				relation = match.Replaced
			}
			sides := [2]snapshot.Platform{}
			for i, text := range []string{tt.baseText, tt.text} {
				p := &sides[i]
				p.Steps = []snapshot.Step{step("FROM root"), step(text, 0)}
				if tt.input != "" {
					p.Steps = []snapshot.Step{step("FROM root"), source(tt.input), step(text, 0, 1)}
					if tt.input == document {
						p.Steps[1] = snapshot.Step{Op: snapshot.OpFile, Environment: -1}
					}
					if tt.input == snapshot.SourceLocal {
						p.Contexts = []snapshot.Context{{Name: "context", Steps: []int{1}}}
					}
				}
				if f := []side{tt.base, tt.pr}[i]; f != nil {
					f(p, &p.Steps[len(p.Steps)-1])
				}
				seal(p)
			}
			last := len(sides[0].Steps) - 1
			got := compareSteps(&sides[0], &sides[1], []match.Pair{{Base: 0, PR: 0, Relation: match.Same}, {Base: last, PR: last, Relation: relation}}, budget())
			if changes := changesOf(got[1]); changes != tt.want {
				t.Errorf("changes = %q, want %q", changes, tt.want)
			}
			for _, c := range got[1].Changes {
				if c.Step.Text != tt.text {
					t.Errorf("the change is of %q, want %q", c.Step.Text, tt.text)
				}
			}
			for _, s := range got {
				if s.Changes == nil {
					t.Error("a list of changes is nil")
				}
			}
		})
	}
}

func TestStepOnOneSide(t *testing.T) {
	p := platformOf("", step("RUN a"), step("RUN ***"), step("RUN ***"))
	p.Steps[0].WithheldAncestor = true
	p.Steps[1].Withheld, p.Steps[1].WithheldAncestor = true, true
	none := platformOf("")
	for _, tt := range []struct {
		relation match.Relation
		want     string
	}{{match.Added, "added"}, {match.Removed, "removed"}} {
		var got []Step
		for i := range p.Steps {
			if tt.relation == match.Added {
				got = append(got, compareSteps(&none, &p, []match.Pair{{Base: -1, PR: i, Relation: tt.relation}}, budget())...)
			} else {
				got = append(got, compareSteps(&p, &none, []match.Pair{{Base: i, PR: -1, Relation: tt.relation}}, budget())...)
			}
		}
		// The second step's text was redacted, so it may be in both builds.
		for i, want := range []string{tt.want, "", tt.want} {
			if changesOf(got[i]) != want || got[i].Withheld != (i < 2) || got[i].AncestorChanged || got[i].Changes == nil {
				t.Errorf("%s step %d = %+v, want changes %q", tt.relation, i, got[i], want)
			}
		}
	}
}

// TestTriggers covers the steps of a base image's ONBUILD instructions, which
// have the text and line of the FROM line.
func TestTriggers(t *testing.T) {
	trigger := func(text string, command byte, input int) snapshot.Step {
		s := step(text, input)
		s.Op, s.SourceKind = snapshot.OpExec, ""
		s.Fingerprints.Command = fingerprint(command)
		return s
	}
	image := func(text string, command byte) snapshot.Step {
		s := step(text)
		s.Fingerprints.Command = fingerprint(command)
		return s
	}
	const line, renamed = "FROM base AS x", "FROM base AS y"
	two := snapshotOf(platformOf("", image(line, 1), trigger(line, 2, 0), trigger(line, 3, 1)))
	three := snapshotOf(platformOf("", image(line, 9), trigger(line, 2, 0), trigger(line, 4, 1), trigger(line, 3, 2)))
	other := snapshotOf(platformOf("", image(renamed, 9), trigger(renamed, 2, 0), trigger(renamed, 4, 1)))
	for _, tt := range []struct {
		name     string
		base, pr *snapshot.Snapshot
		want     []string
	}{
		{"one more in the middle", two, three, []string{"same base-image", "same ", "same other-field", "added other-field"}},
		{"one fewer", three, two, []string{"same base-image", "same ", "same other-field", "removed "}},
		{"under a renamed stage", two, other, []string{"replaced base-image", "replaced ", "replaced other-field"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			seal(&tt.base.Platforms[0])
			seal(&tt.pr.Platforms[0])
			var got []string
			for _, s := range Builds(tt.base, tt.pr).Platforms[0].Steps {
				got = append(got, string(s.Relation)+" "+changesOf(s))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("steps = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMovedStep(t *testing.T) {
	base := platformOf("", step("FROM a"), step("RUN b", 0), step("RUN c", 1), step("RUN d", 0))
	pr := platformOf("", step("FROM a"), step("RUN c", 0), step("RUN b", 1), step("RUN d", 0))
	for i, p := range []*snapshot.Platform{&base, &pr} {
		for j := range p.Steps {
			p.Steps[j].Fingerprints.Command = fingerprint([]byte{0, 1, 2, 3, 0, 2, 1, 4}[4*i+j])
		}
		seal(p)
	}
	got := compareSteps(&base, &pr, []match.Pair{
		{Base: 0, PR: 0, Relation: match.Same}, {Base: 2, PR: 1, Relation: match.Moved}, {Base: 1, PR: 2, Relation: match.Same}, {Base: 3, PR: 3, Relation: match.Moved},
	}, budget())
	// The last step moved in the file and still reads the same step.
	for i, want := range []string{"", "moved", "", "other-field"} {
		if changesOf(got[i]) != want {
			t.Errorf("changes of step %d = %q, want %q", i, changesOf(got[i]), want)
		}
	}
}

func TestCopyFromAnotherStage(t *testing.T) {
	steps := func(text string, from int) snapshot.Platform {
		p := platformOf("", step("FROM a AS x"), step("FROM b AS y"), step(text, from))
		p.Steps[1].Fingerprints.Command = fingerprint(1)
		return p
	}
	base := steps("COPY --from=x /f /", 0)
	seal(&base)
	pairs := []match.Pair{{Relation: match.Same}, {Base: 1, PR: 1, Relation: match.Same}, {Base: 2, PR: 2, Relation: match.Replaced}}
	for _, tt := range []struct {
		text string
		from int
		want string
	}{
		{"COPY --from=y /f /", 1, "instruction"},
		{"COPY --from=z /f /", 0, ""},
		{"COPY  --from=x /f /", 1, ""},
	} {
		pr := steps(tt.text, tt.from)
		seal(&pr)
		if got := changesOf(compareSteps(&base, &pr, pairs, budget())[2]); got != tt.want {
			t.Errorf("changes of %q that reads step %d = %q, want %q", tt.text, tt.from, got, tt.want)
		}
	}
}

func TestStepFlags(t *testing.T) {
	type flags struct{ ancestor, withheld, ignore bool }
	for _, tt := range []struct {
		name   string
		change func(p *snapshot.Platform)
		want   flags
	}{
		{"nothing", func(*snapshot.Platform) {}, flags{}},
		{"ancestor", func(p *snapshot.Platform) { p.Steps[1].Fingerprints.Ancestor = fingerprint(9) }, flags{ancestor: true}},
		{"withheld ancestor", func(p *snapshot.Platform) { p.Steps[1].WithheldAncestor = true }, flags{withheld: true}},
		{"withheld context", func(p *snapshot.Platform) { p.Contexts[1].Withheld = true }, flags{withheld: true}},
		{"patterns", func(p *snapshot.Platform) { p.Contexts[1].IgnorePatterns = []string{"b"} }, flags{ignore: true}},
		{"patterns of a context that the step does not read", func(p *snapshot.Platform) { p.Contexts[0].IgnorePatterns = []string{"b"} }, flags{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for changed := range 2 {
				sides := [2]snapshot.Platform{}
				for i := range sides {
					sides[i] = platformOf("", source(snapshot.SourceLocal), step("COPY a .", 2), source(snapshot.SourceLocal))
					sides[i].Contexts = []snapshot.Context{
						{Name: "x", Steps: []int{0}, IgnorePatterns: []string{"a"}},
						{Name: "y", Steps: []int{2}, IgnorePatterns: []string{"a"}},
					}
					seal(&sides[i])
				}
				tt.change(&sides[changed])
				got := compareSteps(&sides[0], &sides[1], []match.Pair{{Base: 1, PR: 1, Relation: match.Same}}, budget())[0]
				if f := (flags{got.AncestorChanged, got.Withheld, got.IgnoreChanged}); f != tt.want {
					t.Errorf("flags with side %d changed = %+v, want %+v", changed, f, tt.want)
				}
				if len(got.Changes) > 0 {
					t.Errorf("changes = %+v, want none", got.Changes)
				}
			}
		})
	}
}

func TestVariablesAreCapped(t *testing.T) {
	const limit = 5
	var base, pr []snapshot.EnvVar
	for i := range 2 * limit {
		name := fmt.Sprintf("V%03d", i)
		base = append(base, snapshot.EnvVar{Name: name, Value: fingerprint(1)})
		pr = append(pr, snapshot.EnvVar{Name: name, Value: fingerprint(2)})
	}
	d := diffEnvironments(base, pr, limit)
	if len(d.changed) != limit || d.omitted != limit || d.changed[0] != "V000" || d.namesDiffer {
		t.Errorf("diffEnvironments() = %d names from %q, names differ %v", len(d.changed), d.changed[0], d.namesDiffer)
	}
	if d := diffEnvironments(base, pr[:len(pr)-1], limit); !d.namesDiffer {
		t.Error("a name that is missing after the cap was not found")
	}
}

// TestVariableBudget checks that environments past the budget give no change,
// and none of another field, since the names may be what differs.
func TestVariableBudget(t *testing.T) {
	sides := [2]snapshot.Platform{}
	for i := range sides {
		p := platformOf("", step("RUN a"), step("RUN b", 0))
		p.Steps[0].Environment, p.Steps[1].Environment = 0, 1
		for j := range 2 {
			p.Environments = append(p.Environments, []snapshot.EnvVar{{Name: "A", Value: fingerprint(byte(10*i + j))}})
		}
		p.Steps[1].Fingerprints.Other = fingerprint(byte(i))
		seal(&p)
		sides[i] = p
	}
	lim := budget()
	lim.Compared = 3
	first, second := match.Pair{Relation: match.Same}, match.Pair{Base: 1, PR: 1, Relation: match.Same}
	got := compareSteps(&sides[0], &sides[1], []match.Pair{first, first, second}, lim)
	if changesOf(got[0]) != "environment:A" || changesOf(got[1]) != "environment:A" || changesOf(got[2]) != "" || !got[2].AncestorChanged || got[1].NotExamined || !got[2].NotExamined || lim.Compared != 1 {
		t.Errorf("steps = %+v with %d left, want a change of A in the first pair only, and 1", got, lim.Compared)
	}
	for i := range sides {
		sides[i].Environments = [][]snapshot.EnvVar{{}, {{Name: "A"}}}
	}
	lim.Compared = 0
	if got := compareSteps(&sides[0], &sides[1], []match.Pair{second}, lim); changesOf(got[0]) != "other-field" {
		t.Errorf("changes with an equal environment and no budget = %q, want other-field", changesOf(got[0]))
	}
}

// TestCollapsedStages covers stages that share a step in one build only.
func TestCollapsedStages(t *testing.T) {
	image := func(text string, id byte) snapshot.Step {
		s := step(text)
		s.Fingerprints.Command = fingerprint(id)
		return s
	}
	shared := func() *snapshot.Snapshot {
		return snapshotOf(platformOf("", image("FROM x AS api", 1), step("COPY a .", 0)))
	}
	split := func() *snapshot.Snapshot {
		return snapshotOf(platformOf("", image("FROM y AS api", 2), step("COPY a .", 0), image("FROM x AS web", 1), step("COPY a .", 2)))
	}
	const gone = "removed" + " removed"
	for _, tt := range []struct {
		name     string
		base, pr *snapshot.Snapshot
		withheld bool
		want     []string
	}{
		{"split", shared(), split(), false, []string{"replaced base-image", "same ", "added ", "added "}},
		{"split, withheld", shared(), split(), true, []string{"replaced base-image", "same ", "added ", "added "}},
		{"shared", split(), shared(), false, []string{"replaced base-image", "same ", gone, gone}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, s := range []*snapshot.Snapshot{tt.base, tt.pr} {
				p := &s.Platforms[0]
				for i := range p.Steps {
					p.Steps[i].Withheld = tt.withheld && p.Steps[i].Op == snapshot.OpFile
				}
				seal(p)
			}
			var got []string
			for _, s := range Builds(tt.base, tt.pr).Platforms[0].Steps {
				got = append(got, string(s.Relation)+" "+changesOf(s))
				if s.Relation == match.Added && (s.AncestorChanged || s.Withheld != (tt.withheld && s.PR == 3)) {
					t.Errorf("step %+v has another ancestor, or is not withheld as it should", s)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("steps = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRedactedInOneBuild covers a line that only one build redacts, because only
// that build has the credential.
func TestRedactedInOneBuild(t *testing.T) {
	line := func(text string, input int) snapshot.Step {
		s := step(text, input)
		h := newListHash()
		h.add([]byte(text))
		s.Fingerprints.Command = snapshot.Fingerprint(h.sum())
		s.Withheld = strings.Contains(text, "***")
		return s
	}
	builds := func(texts ...string) *snapshot.Snapshot {
		p := platformOf("", step("FROM a"))
		for i, text := range texts {
			p.Steps = append(p.Steps, line(text, i))
		}
		seal(&p)
		return snapshotOf(p)
	}
	many, more := []string{}, []string{"RUN x"}
	for i := range DefaultLimits().Redacted + 1 {
		many = append(many, fmt.Sprintf("RUN %d ***", i))
		more = append(more, "RUN x")
	}
	for _, tt := range []struct {
		name     string
		clear    []string
		redacted []string
		want     string
	}{
		{name: "the only line", clear: []string{"RUN curl abc"}, redacted: []string{"RUN curl ***"}},
		{name: "behind another line", clear: []string{"RUN x", "COPY b .", "RUN curl abc"}, redacted: []string{"RUN curl ***", "COPY b .", "RUN x"}},
		{name: "extra line that can be the redacted one", clear: []string{"RUN curl abc", "RUN curl abd"}, redacted: []string{"RUN curl ***"}},
		{name: "extra line that cannot be", clear: []string{"RUN curl abc", "RUN wget"}, redacted: []string{"RUN curl ***"}, want: "RUN wget"},
		{name: "extra line that ends in another way", clear: []string{"RUN curl abc y", "RUN curl abd x"}, redacted: []string{"RUN curl *** y"}, want: "RUN curl abd x"},
		{name: "extra line that starts in another way", clear: []string{"RUN curl abc y", "RUN wget file y"}, redacted: []string{"RUN curl *** y"}, want: "RUN wget file y"},
		{name: "another line where the redacted one can be", clear: []string{"RUN curl abc"}, redacted: []string{"RUN x", "RUN curl ***"}},
		{name: "redacted keyword", clear: []string{"RUN x", "RUN y"}, redacted: []string{"*** y"}, want: "RUN x"},
		{name: "part of the keyword redacted", clear: []string{"RUN x", "RUN y"}, redacted: []string{"R*** y"}, want: "RUN x"},
		{name: "other white space", clear: []string{"RUN  curl  abc", "RUN wget"}, redacted: []string{"RUN wget", "RUN curl ***"}},
		{name: "extra line of another instruction", clear: []string{"RUN curl abc", "COPY curl abc"}, redacted: []string{"RUN curl ***"}, want: "COPY curl abc"},
		{name: "more redacted lines than are checked", clear: more, redacted: many},
	} {
		for _, swap := range []bool{false, true} {
			base, pr := builds(tt.redacted...), builds(tt.clear...)
			if swap {
				base, pr = pr, base
			}
			got := []string{}
			for _, s := range Builds(base, pr).Platforms[0].Steps {
				for _, c := range s.Changes {
					got = append(got, c.Step.Text)
				}
				if len(s.Changes) == 0 && s.PR != 0 && !s.Withheld {
					t.Errorf("%s: step %+v is not withheld", tt.name, s)
				}
			}
			if strings.Join(got, ",") != tt.want {
				t.Errorf("%s, swapped %v: changed lines = %q, want %q", tt.name, swap, got, tt.want)
			}
		}
	}
}

// TestSameTextBehindWithheld checks that a line is not called added or removed
// when the other build has the same line and something before it was withheld.
func TestSameTextBehindWithheld(t *testing.T) {
	for _, withheld := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
		build := func(lines int, secret byte) snapshot.Platform {
			p := platformOf("", step("FROM a"), step("RUN secret", 0))
			p.Steps[1].Withheld = withheld[lines-1]
			p.Steps[1].Fingerprints.Command = fingerprint(secret)
			for i := range lines {
				p.Steps = append(p.Steps, step("RUN a", i+1))
			}
			seal(&p)
			return p
		}
		want := [2]string{"added", "removed"}
		if withheld[0] || withheld[1] {
			want = [2]string{}
		}
		one, two := build(1, 1), build(2, 2)
		added := compareSteps(&one, &two, []match.Pair{{Base: -1, PR: 3, Relation: match.Added}}, budget())
		removed := compareSteps(&two, &one, []match.Pair{{Base: 3, PR: -1, Relation: match.Removed}}, budget())
		if got := [2]string{changesOf(added[0]), changesOf(removed[0])}; got != want {
			t.Errorf("withheld %v: changes = %q, want %q", withheld, got, want)
		}
	}
}

// TestRepeatedLineBehindWithheld checks that a repeated line shows no change
// when what was withheld can have paired it with the wrong one.
func TestRepeatedLineBehindWithheld(t *testing.T) {
	for _, withheld := range []bool{false, true} {
		sides := [2]snapshot.Platform{}
		for i := range sides {
			p := platformOf("", step("FROM a"), step("RUN secret", 0), step("RUN a", 1), step("RUN a", 2))
			p.Steps[1].Withheld = withheld
			p.Steps[1].Fingerprints.Command = fingerprint(byte(i))
			p.Steps[3].Fingerprints.Other = fingerprint(1)
			seal(&p)
			sides[i] = p
		}
		got := compareSteps(&sides[0], &sides[1], []match.Pair{{Base: 2, PR: 3, Relation: match.Same}}, budget())[0]
		want := "other-field"
		if withheld {
			want = ""
		}
		if changesOf(got) != want || got.Withheld != withheld {
			t.Errorf("withheld %v: step = %+v, want change %q", withheld, got, want)
		}
	}
}

// TestAnotherRef checks that a step which reads another ref of a repository is
// compared with the base step that read that ref, when there is one.
func TestAnotherRef(t *testing.T) {
	platform := func(refs ...byte) snapshot.Platform {
		p := platformOf("", step("FROM a"))
		for _, ref := range refs {
			repository := source(snapshot.SourceGit)
			repository.Fingerprints.Command, repository.Material = fingerprint(ref), fingerprint(ref)
			add := step(fmt.Sprintf("ADD r#%d .", ref), 0, len(p.Steps))
			add.Op, add.Fingerprints.Command = snapshot.OpFile, fingerprint(9)
			p.Steps = append(p.Steps, repository, add)
		}
		seal(&p)
		return p
	}
	pr := platform(2)
	for _, tt := range []struct {
		refs []byte
		want string
	}{{[]byte{1}, "instruction"}, {[]byte{1, 2}, ""}, {[]byte{1, 3}, "instruction"}} {
		base := platform(tt.refs...)
		pair := match.Pair{Base: 2, PR: 2, Relation: match.Replaced}
		if got := changesOf(compareSteps(&base, &pr, []match.Pair{pair}, budget())[0]); got != tt.want {
			t.Errorf("refs %v: changes = %q, want %q", tt.refs, got, tt.want)
		}
	}
}

// TestNewCommitInAnotherStage checks that a step paired with another stage's is
// compared with the one at its own place, although the commit there is new.
func TestNewCommitInAnotherStage(t *testing.T) {
	stage := func(commit byte, images ...string) snapshot.Platform {
		p := platformOf("")
		for _, image := range images {
			n := len(p.Steps)
			repository := source(snapshot.SourceGit)
			repository.Material = fingerprint(commit)
			from := step("FROM " + image)
			from.Fingerprints.Command = fingerprint(image[0])
			p.Steps = append(p.Steps, from, repository, step("ADD r .", n, n+1))
		}
		seal(&p)
		return p
	}
	base, pr := stage(1, "a", "b"), stage(2, "a")
	got := compareSteps(&base, &pr, []match.Pair{{Base: 5, PR: 2, Relation: match.Same}}, budget())[0]
	if got.AncestorChanged || changesOf(got) != "" {
		t.Errorf("step = %+v, want it to be compared with the ADD on the same image", got)
	}
}

func TestKeywordRedacted(t *testing.T) {
	for _, tt := range []struct {
		text     string
		withheld bool
		want     bool
	}{{"***", true, true}, {" C*** a .", true, true}, {"COPY *** .", true, false}, {"C*** a .", false, false}} {
		if got := KeywordRedacted(&snapshot.Step{Text: tt.text, Withheld: tt.withheld}); got != tt.want {
			t.Errorf("KeywordRedacted(%q, withheld %v) = %v, want %v", tt.text, tt.withheld, got, tt.want)
		}
	}
}

func TestLineEndRedacted(t *testing.T) {
	for text, want := range map[string]bool{"r\\***": true, "r\\ \t***": true, "r`***": true, "r***": false, "r\\": false, "***\\": false} {
		if got := LineEndRedacted(text); got != want {
			t.Errorf("LineEndRedacted(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestPattern(t *testing.T) {
	for _, tt := range []struct {
		hidden, line string
		want         bool
	}{
		{"curl *** -o a", "curl secret -o a", true},
		{"curl *** -o a", "curl secret -o b", false},
		{"curl *** -o a", "wget secret -o a", false},
		{"ab***bc", "abc", false},
	} {
		if got := NewPattern(tt.hidden).Matches(tt.line); got != tt.want {
			t.Errorf("NewPattern(%q).Matches(%q) = %v, want %v", tt.hidden, tt.line, got, tt.want)
		}
	}
}
