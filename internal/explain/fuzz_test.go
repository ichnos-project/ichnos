package explain

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// fuzzSteps reads the steps of a small build, four bytes for each: its text,
// its kind, its inputs and what else can differ. version stands for what the
// build found behind each URL and in each context, which one build loads once.
func fuzzSteps(data []byte, version byte) []snapshot.Step {
	steps := []snapshot.Step{from("a")}
	for ; len(data) >= 4 && len(steps) < 40; data = data[4:] {
		text, kind, inputs, rest := data[0], data[1], data[2], data[3]
		n := len(steps)
		first, second := int(inputs>>4)%n, int(inputs&15)%n
		name := [...]string{"a", "b", "c", "d", "e secret", "secret f", "g", "h"}[text%8]
		s := run(name, int(kind>>4)%4-1, first)
		switch kind % 10 {
		case 0, 1:
		case 2:
			s = file("COPY "+name, s.Vertex, first, second)
		case 3:
			s = file("ADD "+name, s.Vertex, first)
		case 4:
			s = file("WORKDIR "+name, s.Vertex, first)
		case 5:
			s = from(name)
		case 6:
			s = file("", s.Vertex)
			s.Fingerprints.Command = id(name)
		case 7:
			s = source(snapshot.SourceLocal, name, fmt.Sprint(version%2))
		case 8:
			s = source(snapshot.SourceHTTP, name, fmt.Sprint(version%2))
		case 9:
			s = git(name, fmt.Sprint(rest%4))
		}
		if rest&4 != 0 {
			s.Fingerprints.Other = id("other")
		}
		if rest&3 == 3 && s.Op != snapshot.OpSource {
			s.Fingerprints.Paths = id(name)
		}
		if rest&8 != 0 && s.Op == snapshot.OpExec {
			s.Environment = int(rest>>4) % 4
		}
		steps = append(steps, s)
	}
	return steps
}

func fuzzBuild(steps []snapshot.Step, flags byte, values string, hide func(*snapshot.Step)) *snapshot.Snapshot {
	steps = slices.Clone(steps)
	envs := [][]snapshot.EnvVar{}
	for i := range 4 {
		envs = append(envs, []snapshot.EnvVar{{Name: "A", Value: id(i / 2)}, {Name: "B", Value: id(i / 2)}, {Name: "TOKEN", Withheld: true}})
	}
	for i := range steps {
		if e := steps[i].Environment; e >= 0 {
			steps[i].Withheld = true
			steps[i].Fingerprints.Ancestor = id(values, e/2, i, steps[i])
		}
		if hide != nil {
			hide(&steps[i])
		}
	}
	s := build(int(flags&1), steps...)
	s.Platforms[0].Environments = envs
	switch flags >> 1 & 3 {
	case 1:
		s.Cache.NoCache = &snapshot.NoCache{Stages: []string{}}
	case 2:
		s.Cache.NoCache = &snapshot.NoCache{Stages: []string{"a", "a long stage name"}}
	}
	return s
}

// fuzzLimits are low enough for a small build to reach each of them.
func fuzzLimits(b byte) (compare.Limits, limits) {
	n := int(b % 4)
	lim := defaultLimits()
	lim.changes, lim.reportChanges = 1+n, 2+n
	lim.inputs, lim.reportInputs = 2+4*n, 10+20*n
	lim.text, lim.name = 6+n, 4+n
	return compare.Limits{Variables: 1, Compared: 2 + 8*n, Redacted: n}, lim
}

// leftOut returns how a report made with low limits hides what the full one
// has. It returns "" when each miss says what it leaves out.
func leftOut(low, full *report.Report) string {
	for i := range full.Platforms {
		for j := range full.Platforms[i].Misses {
			l, f := &low.Platforms[i].Misses[j], &full.Platforms[i].Misses[j]
			says := slices.Contains(l.Possible, report.PossibleNotExamined) || slices.Contains(l.Possible, report.PossibleWithheldInput)
			if found := len(l.Changes) + l.OmittedChanges; found < len(f.Changes)+f.OmittedChanges && !says {
				return fmt.Sprintf("miss %d has %d changes of %d, and possible causes %q", j, found, len(f.Changes)+f.OmittedChanges, l.Possible)
			}
			if l.Cause != report.CauseUnknown && l.Cause != f.Cause {
				return fmt.Sprintf("miss %d has cause %q, but %q without limits", j, l.Cause, f.Cause)
			}
		}
	}
	return ""
}

// hide returns text as redaction would leave it, with "secret" removed and
// perhaps something around it.
func hide(text string, how byte) string {
	switch how % 5 {
	case 0:
		return "***" + text[strings.Index(text, "secret")+len("secret"):]
	case 1:
		return text[:1] + "***"
	case 2:
		return "***"
	}
	return strings.Replace(text, "secret", "***", 1)
}

// FuzzReport compares two small builds, with the usual limits and with low
// ones, then one build with itself after different values were withheld from
// each, and then two builds of stages with the model of BuildKit's cache keys.
func FuzzReport(f *testing.F) {
	f.Add([]byte{}, []byte{}, byte(0), byte(0))
	f.Add([]byte{1, 16, 0, 0, 2, 16, 16, 0}, []byte{2, 16, 0, 0, 1, 16, 16, 0}, byte(1), byte(1))
	f.Add([]byte{0, 7, 0, 0, 1, 18, 1, 0, 2, 5, 0, 0, 1, 18, 49, 0}, []byte{0, 9, 0, 1, 1, 18, 1, 0, 1, 24, 0, 1}, byte(3), byte(6))
	f.Add([]byte{1, 16, 0, 24, 2, 32, 16, 8}, []byte{1, 16, 0, 56, 2, 32, 16, 4}, byte(5), byte(11))
	f.Add([]byte("10"), []byte("%700$20000000000000000000000000000000000000000000700070702\xe580"), byte(']'), byte(0x1c))
	f.Fuzz(func(t *testing.T, a, b []byte, flags, low byte) {
		steps := fuzzSteps(b, 0)
		base, pr := fuzzBuild(fuzzSteps(a, flags>>6), 0, "", nil), fuzzBuild(steps, flags, "", nil)
		compareLow, explainLow := fuzzLimits(low)
		for range 2 {
			full := Report(base, pr, compare.Builds(base, pr))
			if p := problem(full, defaultLimits()); p != "" {
				t.Fatal(p)
			}
			short := reportWithin(base, pr, compare.BuildsWithin(base, pr, compareLow), explainLow)
			if p := problem(short, explainLow); p != "" {
				t.Fatal("with low limits, ", p)
			}
			if p := leftOut(short, full); p != "" {
				t.Fatal(p)
			}
			base, pr = pr, base
		}

		// Only one of the builds has a credential that is in a line of both, so
		// only that one hides the line. Withheld variables differ too, and one
		// build has more white space.
		clean := fuzzBuild(steps, flags, "clean", nil)
		redacted := fuzzBuild(steps, flags, "redacted", func(s *snapshot.Step) {
			if s.Text == "" {
				return
			}
			// White space is not in a fingerprint.
			s.Fingerprints.Command = id(s.Text)
			if low&16 != 0 {
				s.Text = strings.ReplaceAll(s.Text, " ", "  ")
			}
			if strings.Contains(s.Text, "secret") {
				s.Text, s.Withheld = hide(s.Text, low>>5), true
				s.Fingerprints.Command, s.Fingerprints.Ancestor = snapshot.Fingerprint{}, snapshot.Fingerprint{}
			}
		})
		for range 2 {
			for _, p := range Report(clean, redacted, compare.Builds(clean, redacted)).Platforms {
				for _, m := range p.Misses {
					if len(m.Changes) > 0 || m.Cause == report.CauseInputChanged {
						t.Fatalf("line %d has cause %q and changes %+v, but only withheld values differ", m.Step.Lines.Start, m.Cause, m.Changes)
					}
				}
			}
			clean, redacted = redacted, clean
		}

		// Each byte is one choice. After the last, the first option is chosen.
		choices := slices.Concat(a, b)
		next := func(n int) int {
			if len(choices) == 0 {
				return 0
			}
			c := int(choices[0]) % n
			choices = choices[1:]
			return c
		}
		if wrong := checkModel(next, flags&8 != 0, map[report.Cause]int{}); wrong != "" {
			t.Fatal(wrong)
		}
	})
}
