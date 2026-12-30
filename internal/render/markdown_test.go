package render

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/ichnos-project/ichnos/pkg/report"
)

func render(t *testing.T, r *report.Report) string {
	t.Helper()
	var b strings.Builder
	if err := Markdown(t.Context(), &b, r); err != nil {
		t.Fatalf("Markdown() error = %v", err)
	}
	return b.String()
}

func TestCodeSpan(t *testing.T) {
	long := strings.Repeat("a", maxSpanBytes)
	for name, tt := range map[string]struct{ text, want string }{
		"plain":               {"RUN make", "`RUN make`"},
		"mention and HTML":    {"@octocat </details><!--", "`@\u200boctocat </details><!--`"},
		"backtick inside":     {"a ` b", "``a ` b``"},
		"backticks at ends":   {"`a``", "``` `a`` ```"},
		"only a backtick":     {"`", "`` ` ``"},
		"longest run kept":    {strings.Repeat("`", 8), strings.Repeat("`", 9) + " " + strings.Repeat("`", 8) + " " + strings.Repeat("`", 9)},
		"run is cut":          {"a" + strings.Repeat("`", 85) + "b", strings.Repeat("`", 9) + "a" + strings.Repeat("`", 8) + "b" + strings.Repeat("`", 9)},
		"line breaks":         {"a\r\nb\n\n# c\vd\u0085e\u2028f\u2029g", "`a b # c d e f g`"},
		"controls":            {"a\x00b\x1b[31mc\x7f\u009bd", "`ab[31mcd`"},
		"bidirectional":       {"a\u202eb\u2066c\u2069d\u200fe\u061cf", "`abcdef`"},
		"invisible":           {"a\u200bb\ufeffc\U000e0041d\u00ade", "`abcde`"},
		"invalid UTF-8":       {"a\xffb", "`a\ufffdb`"},
		"two mentions":        {"@@a b@c @", "`@\u200b@\u200ba b@\u200bc @\u200b`"},
		"mention rejoined":    {"@\u200d\u2060a", "`@\u200ba`"},
		"pinned image":        {"FROM a@sha256:0f @sha256 @SHA256:0", "`FROM a@sha256:0f @\u200bsha256 @\u200bSHA256:0`"},
		"digest cut short":    {long[:maxSpanBytes-4] + "@sha256:0f", "`" + long[:maxSpanBytes-4] + "\u2026`"},
		"digest that fits":    {long[:maxSpanBytes-8] + "@sha256:0f", "`" + long[:maxSpanBytes-8] + "@sha256:\u2026`"},
		"break cut short":     {long[:maxSpanBytes-3] + "@b", "`" + long[:maxSpanBytes-3] + "\u2026`"},
		"break that fits":     {long[:maxSpanBytes-4] + "@b", "`" + long[:maxSpanBytes-4] + "@\u200b\u2026`"},
		"command cut short":   {long[:maxSpanBytes-2] + "##[error]", "`" + long[:maxSpanBytes-2] + "#\u2026`"},
		"many mentions":       {strings.Repeat("@", 1000), "`" + strings.Repeat("@\u200b", maxSpanBytes/4) + "\u2026`"},
		"already shortened":   {long + "\u2026", "`" + long + "\u2026`"},
		"shortened, cut":      {long[:maxSpanBytes-3] + "\u2026b", "`" + long[:maxSpanBytes-3] + "\u2026`"},
		"workflow command":    {"a ##[error]b ###[c] ##vso[d] #[e]", "`a #\u200b#[error]b #\u200b#\u200b#[c] #\u200b#vso[d] #[e]`"},
		"command rejoined":    {"#\u200b#\ufe0f[error]b", "`#\u200b#[error]b`"},
		"ignorable":           {"a\u3164b\u115f\u034fc\ufe0fd\U000e0100e\u2800f\uffa0\u180bg", "`abcdefg`"},
		"empty":               {"", "`(empty)`"},
		"nothing left":        {" \n\u202e ", "`(empty)`"},
		"other scripts":       {"\u0645\u0631\u062d\u0628\u0627 \u4f60\u597d", "`\u0645\u0631\u062d\u0628\u0627 \u4f60\u597d`"},
		"at the limit":        {long, "`" + long + "`"},
		"over the limit":      {long + "b", "`" + long + "\u2026`"},
		"limit inside a rune": {long[1:] + "\u4f60", "`" + long[1:] + "\u2026`"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := codeSpan(tt.text); got != tt.want {
				t.Errorf("codeSpan(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

// textReport puts each string in another of the fields that come from a build
// record, in every place that Markdown shows them.
func textReport(text, name, platform, stage string) *report.Report {
	step, other := line(4, text), line(2, text+name)
	var changes []report.Change
	for _, kind := range []report.ChangeKind{
		report.ChangeInstruction, report.ChangeAdded, report.ChangeRemoved, report.ChangeMoved, report.ChangeBaseImage,
		report.ChangeEnvironment, report.ChangeRemoteSource, report.ChangeOther,
	} {
		changes = append(changes, report.Change{Kind: kind, Name: name, Step: other})
	}
	var misses []report.Miss
	for _, some := range slices.Collect(slices.Chunk(changes, 4)) {
		misses = append(misses, changed(miss(step, report.CauseInputChanged, 1), some...))
	}
	misses = append(misses, possible(changed(miss(step, report.CauseUnknown, 1), changes...), report.PossibleNoCacheFilter))
	r := compared(platformOf(platform, 1, misses...), platformOf(platform, 1, misses[1:]...), platformOf(platform, 1, misses[2]))
	r.NotCompared = []report.NotCompared{
		{Platform: platform, Reason: report.ReasonOnlyInBase},
		{Platform: name, Reason: report.ReasonOnlyInPR},
		{Platform: text, Reason: report.ReasonNameWithheld},
		{Platform: stage, Reason: "later-reason"},
	}
	r.Cache.NoCacheStages = []string{stage, text}
	return r
}

// readSpans splits Markdown into the text outside code spans, with a mark for
// each span, and the content of the spans. It follows the code span rules of
// https://github.github.com/gfm/#code-spans, and GitHub's limit of 80 backticks.
func readSpans(md string) (outside string, spans []string) {
	var b strings.Builder
	for len(md) > 0 {
		start := strings.IndexByte(md, '`')
		if start < 0 {
			b.WriteString(md)
			break
		}
		b.WriteString(md[:start])
		md = md[start:]
		fence := backticks(md)
		end := closing(md[fence:], fence)
		if fence > 80 || end < 0 {
			b.WriteString(md[:fence])
			md = md[fence:]
			continue
		}
		content := md[fence : fence+end]
		if strings.HasPrefix(content, " ") && strings.HasSuffix(content, " ") && strings.Trim(content, " ") != "" {
			content = content[1 : len(content)-1]
		}
		b.WriteString("\x00")
		spans = append(spans, content)
		md = md[2*fence+end:]
	}
	return b.String(), spans
}

func backticks(s string) int { return len(s) - len(strings.TrimLeft(s, "`")) }

func closing(s string, fence int) int {
	for i := 0; i < len(s); {
		n := backticks(s[i:])
		if n == fence {
			return i
		}
		i += max(n, 1)
	}
	return -1
}

func FuzzMarkdown(f *testing.F) {
	for _, s := range []string{
		"RUN make", "", "`", "``` a", strings.Repeat("`", 79), strings.Repeat("`", 80) + " @octocat", "a\n\n# b", "a\r</details>", "\u202e@octocat",
		"@sha256:@a", "##[error]x", "#\u200b#[error]", "\u115fa\u2800b\U000e0100", "@\ufe0fa\u3164", "$`x`$", "\\`@octocat", "a|b", "<!--", "\xff`\x00`", "` `` ```", strings.Repeat("`a", 200), strings.Repeat("@", 1000), strings.Repeat("##[", 100),
	} {
		f.Add(s, "MODE", "linux/amd64", "builder")
		f.Add("COPY . .", s, s, s)
	}
	plain := markdown(textReport("a", "b", "c", "d"))
	wantOutside, wantSpans := readSpans(plain)
	f.Fuzz(func(t *testing.T, text, name, platform, stage string) {
		got := markdown(textReport(text, name, platform, stage))
		outside, spans := readSpans(got)
		if outside != wantOutside {
			t.Fatalf("text changed the Markdown outside its code spans:\n%q\nwant\n%q", outside, wantOutside)
		}
		if len(spans) != len(wantSpans) {
			t.Fatalf("got %d code spans, want %d", len(spans), len(wantSpans))
		}
		for _, s := range spans {
			safe := strings.NewReplacer("@\u200b", "", "@sha256:", "", "\u200b#", "#").Replace(s)
			if strings.Contains(safe, "@") || strings.Contains(s, "##") {
				t.Errorf("code span %q has a mention or a workflow command", s)
			}
			if c, found := findHidden(safe); found {
				t.Errorf("code span %q has the hidden character %U", s, c)
			}
			if len(s) > maxSpanBytes+len("\u2026") || !utf8.ValidString(s) {
				t.Errorf("code span %q is too long or not UTF-8", s)
			}
			if strings.ContainsFunc(s, func(c rune) bool { return c != ' ' && unicode.IsSpace(c) }) {
				t.Errorf("code span %q has white space other than a space", s)
			}
		}
		// A line that starts with three backticks can open a code block.
		if strings.Contains("\n"+got, "\n`") {
			t.Errorf("a line starts with a backtick:\n%s", got)
		}
	})
}

func TestNotComparedIsNeverNoMisses(t *testing.T) {
	reports := goldenReports()
	contradiction := compared(platformOf("linux/amd64", 9))
	contradiction.Status = report.StatusPRNoSteps
	reports["not compared, with a platform"] = contradiction
	for name, r := range reports {
		if r.Status == report.StatusCompared && len(r.Platforms) > 0 {
			continue
		}
		got := render(t, r)
		if !strings.Contains(got, "were not compared") || strings.Contains(got, "No step missed") {
			t.Errorf("%s does not say that the builds were not compared:\n%s", name, got)
		}
	}
}

func TestMarkdownFitsAComment(t *testing.T) {
	for _, long := range []string{strings.Repeat("\u4f60", 1000), strings.Repeat("@", 1000), strings.Repeat("##[", 400)} {
		t.Run(long[:3], func(t *testing.T) { checkFits(t, long) })
	}
}

func checkFits(t *testing.T, long string) {
	t.Helper()
	independent := changed(miss(line(3, long), report.CauseInputChanged, math.MaxInt64), manyChanges(line(2, long), 100)...)
	var misses []report.Miss
	for range 5000 {
		misses = append(misses, independent)
	}
	followers := []report.Miss{independent}
	for range 5000 {
		followers = append(followers, follows(changed(miss(line(9, long), report.CauseEarlierMiss, math.MaxInt64), manyChanges(line(2, long), 1)...), 0))
	}
	withFollowers := []report.Miss{independent}
	for range 12 {
		n := len(withFollowers)
		follower := follows(miss(line(9, "RUN b"), report.CauseEarlierMiss, 1), n)
		withFollowers = append(withFollowers, independent, follower, follower)
	}
	for name, tt := range map[string]struct {
		platforms int
		misses    []report.Miss
		want      []string
	}{
		"independent misses": {1, misses, []string{"first one: 4999<", "- Only in the JSON report: 4989 more."}},
		"following misses":   {1, followers, []string{"5000 later steps that build on it missed too, with 2562047788015h 12m", "change of their own: line 9."}},
		"later followers":    {1, withFollowers, []string{"first one: 36<", "- Only in the JSON report: 6 more."}},
		"dropped followers":  {300, withFollowers, []string{"Other misses that are only in the JSON report: 36."}},
		"many platforms":     {300, misses, []string{"Other misses that are only in the JSON report: 4999.", "Platforms that are only in the JSON report: "}},
	} {
		t.Run(name, func(t *testing.T) {
			var platforms []report.Platform
			for range tt.platforms {
				platforms = append(platforms, platformOf(long, 1, tt.misses...))
			}
			r := compared(platforms...)
			for range 300 {
				for _, reason := range []report.Reason{report.ReasonOnlyInBase, report.ReasonOnlyInPR, report.ReasonNameWithheld, "later-reason"} {
					r.NotCompared = append(r.NotCompared, report.NotCompared{Platform: long, Reason: reason})
				}
				r.Cache.NoCacheStages = append(r.Cache.NoCacheStages, long)
			}
			got := render(t, r)
			if len(got) > maxMarkdownBytes {
				t.Errorf("Markdown() wrote %d bytes, want at most %d", len(got), maxMarkdownBytes)
			}
			for _, want := range append(tt.want, " and 295 more.\n") {
				if !strings.Contains(got, want) {
					t.Errorf("Markdown() does not contain %q", want)
				}
			}
			if strings.Count(got, "<details>") != strings.Count(got, "</details>") {
				t.Error("Markdown() leaves a details element open")
			}
		})
	}
}

// TestFoldMisses checks that each miss is shown or counted once, also when
// Follows is wrong.
func TestFoldMisses(t *testing.T) {
	at := func(i int) report.Miss { return follows(miss(line(1, "RUN a"), report.CauseEarlierMiss, 2), i) }
	first := miss(line(1, "RUN a"), report.CauseNoCache, 2)
	for name, tt := range map[string]struct {
		misses    []report.Miss
		followers []int
	}{
		"none":                {nil, nil},
		"two roots":           {[]report.Miss{first, first, at(1), at(0), at(1)}, []int{1, 2}},
		"follows a follower":  {[]report.Miss{first, first, at(1), at(2)}, []int{0, 2}},
		"follows itself":      {[]report.Miss{first, at(1)}, []int{0, 0}},
		"follows a later one": {[]report.Miss{at(1), first}, []int{0, 0}},
		"out of range":        {[]report.Miss{first, at(-1), at(9)}, []int{0, 0, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []int
			for _, r := range foldMisses(tt.misses) {
				got = append(got, r.followers.steps)
				if want := int64(2 * r.followers.steps); r.followers.millis != want {
					t.Errorf("millis = %d, want %d", r.followers.millis, want)
				}
			}
			if !slices.Equal(got, tt.followers) {
				t.Errorf("foldMisses() followers = %v, want %v", got, tt.followers)
			}
		})
	}
}

func TestDuration(t *testing.T) {
	for ms, want := range map[int64]string{
		1: "1ms", 999: "999ms", 1000: "1.0s", 59_999: "59.9s", 60_000: "1m 0s", 3_599_999: "59m 59s", 3_600_000: "1h 0m",
		math.MaxInt64: "2562047788015h 12m",
	} {
		if got := duration(ms); got != want {
			t.Errorf("duration(%d) = %q, want %q", ms, got, want)
		}
	}
}

// TestCostSharedWithAnotherMiss checks that the time of a step that may depend on
// two misses is not promised to the first of them alone.
func TestCostSharedWithAnotherMiss(t *testing.T) {
	first, other := miss(line(1, "RUN a"), report.CauseInputChanged, 0), miss(line(3, "COPY b ."), report.CauseUnknown, 0)
	after := func(root int, ms int64) report.Miss {
		return follows(miss(line(4, "RUN c"), report.CauseEarlierMiss, ms), root)
	}
	withChange := func(m report.Miss) report.Miss {
		m.Changes = []report.Change{{Kind: report.ChangeInstruction, Step: m.Step}}
		return m
	}
	const two, three = "2 later steps that build on it missed too, with 9ms of step time.", "3 later steps that build on it missed too, with 15ms of step time."
	for _, tt := range []struct {
		name   string
		misses []report.Miss
		want   []string
	}{
		{"before the other", []report.Miss{first, after(0, 4), after(0, 5), other}, []string{two, ""}},
		{
			"one after the other",
			[]report.Miss{first, after(0, 4), other, after(0, 5)},
			[]string{two + " Fixing this step alone may not save all of that: 1 of the later steps, with 5ms, may also depend on another miss.", ""},
		},
		{
			"two after the other",
			[]report.Miss{first, after(0, 4), other, after(0, 5), after(3, 6)},
			[]string{three + " Fixing this step alone may not save all of that: 2 of the later steps, with 11ms, may also depend on another miss.", ""},
		},
		{
			"a part of the time unknown",
			[]report.Miss{first, after(0, 9), other, after(0, 0)},
			[]string{"2 later steps that build on it missed too, with at least 9ms of step time. Fixing this step alone may not save all of that: 1 of the later steps may also depend on another miss.", ""},
		},
		{
			"no time known",
			[]report.Miss{first, other, after(0, 0), after(0, 0)},
			[]string{"2 later steps that build on it missed too.", ""},
		},
		{
			"with a change of its own",
			[]report.Miss{first, other, withChange(after(0, 5))},
			[]string{"1 later step that builds on it missed too, with 5ms of step time. Of those, these also have a change of their own: line 4. " +
				"Fixing this step alone may not save all of that: 1 of the later steps, with 5ms, may also depend on another miss.", ""},
		},
		{"of the last miss", []report.Miss{first, other, after(1, 4), after(1, 5)}, []string{"", two}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			roots := foldMisses(tt.misses)
			got := make([]string, len(roots))
			for i := range roots {
				got[i] = roots[i].cost()
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("cost() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFollowersWithoutTime(t *testing.T) {
	first := miss(line(1, "RUN a"), report.CauseNoCache, 0)
	at := func(ms int64) report.Miss { return follows(miss(line(2, "RUN b"), report.CauseEarlierMiss, ms), 0) }
	for want, misses := range map[string][]report.Miss{
		"2 later steps that build on it missed too, with 9ms of step time.":          {first, at(4), at(5)},
		"2 later steps that build on it missed too, with at least 4ms of step time.": {first, at(4), at(0)},
		"2 later steps that build on it missed too.":                                 {first, at(0), at(0)},
	} {
		if got := foldMisses(misses)[0].cost(); got != want {
			t.Errorf("cost() = %q, want %q", got, want)
		}
	}
}

// hiddenRanges are the characters that no output may hold as they are: the
// Default_Ignorable_Code_Point ranges of
// https://www.unicode.org/Public/UCD/latest/ucd/DerivedCoreProperties.txt, then
// the controls, the line separators, the annotation marks and the blank U+2800.
func hiddenRanges() [][2]rune {
	return [][2]rune{
		{0xad, 0xad},
		{0x34f, 0x34f},
		{0x61c, 0x61c},
		{0x115f, 0x1160},
		{0x17b4, 0x17b5},
		{0x180b, 0x180f},
		{0x200b, 0x200f},
		{0x202a, 0x202e},
		{0x2060, 0x206f},
		{0x3164, 0x3164},
		{0xfe00, 0xfe0f},
		{0xfeff, 0xfeff},
		{0xffa0, 0xffa0},
		{0xfff0, 0xfff8},
		{0x1bca0, 0x1bca3},
		{0x1d173, 0x1d17a},
		{0xe0000, 0xe0fff},
		{0x00, 0x1f},
		{0x7f, 0x9f},
		{0x2028, 0x2029},
		{0xfff9, 0xfffb},
		{0x2800, 0x2800},
	}
}

func findHidden(s string) (c rune, found bool) {
	for _, c := range s {
		for _, r := range hiddenRanges() {
			if r[0] <= c && c <= r[1] {
				return c, true
			}
		}
	}
	return 0, false
}

// hiddenText has every character of hiddenRanges, with a letter after each.
func hiddenText() string {
	var b strings.Builder
	for _, r := range hiddenRanges() {
		for c := r[0]; c <= r[1]; c++ {
			b.WriteRune(c)
			b.WriteByte('x')
		}
	}
	return b.String()
}

func TestHiddenCharactersAreDropped(t *testing.T) {
	if c, found := findHidden(oneLine(hiddenText())); found {
		t.Errorf("oneLine() kept %U", c)
	}
}

// TestLongTextHidesNoMiss checks that the author of a pull request cannot push
// misses out of the report with text that grows when it is made safe.
func TestLongTextHidesNoMiss(t *testing.T) {
	for _, text := range []string{strings.Repeat("@", 1000), strings.Repeat("##[", 400), strings.Repeat("`", 1000)} {
		var changes []report.Change
		for range 100 {
			changes = append(changes, report.Change{Kind: report.ChangeEnvironment, Name: text, Step: line(2, text)})
		}
		big := changed(miss(line(3, text), report.CauseInputChanged, 1), changes...)
		platform := platformOf(text, 1, slices.Repeat([]report.Miss{big}, maxOtherMisses+1)...)
		got := render(t, compared(platform))
		if n := strings.Count(got, "- **Line 3:**"); n != maxOtherMisses {
			t.Errorf("text %.9q: Markdown() shows %d other misses, want %d", text, n, maxOtherMisses)
		}
		got = render(t, compared(slices.Repeat([]report.Platform{platform}, 8)...))
		if n := strings.Count(got, "The first cache miss is"); n != 8 || len(got) > maxMarkdownBytes {
			t.Errorf("text %.9q: Markdown() shows %d platforms in %d bytes, want 8 in at most %d", text, n, len(got), maxMarkdownBytes)
		}
	}
}

// TestAdviceOnce checks that a later miss says what to do, unless a miss before
// it already did.
func TestAdviceOnce(t *testing.T) {
	got := render(t, compared(platformOf("p", 1,
		miss(line(1, "RUN a"), report.CauseNoCache, 0),
		miss(line(2, "RUN b"), report.CauseNoCache, 0),
		miss(line(3, "RUN c"), report.CauseEvicted, 0),
		miss(line(4, "RUN d"), report.CauseEvicted, 0),
	)))
	for _, cause := range []report.Cause{report.CauseNoCache, report.CauseEvicted} {
		m := miss(line(1, ""), cause, 0)
		if advice := explain(&m, &report.Cache{}).advice[0]; strings.Count(got, advice) != 1 {
			t.Errorf("Markdown() says %q %d times, want once:\n%s", advice, strings.Count(got, advice), got)
		}
	}
}

func TestOtherMissesKeepsWhatFits(t *testing.T) {
	small := miss(line(1, "RUN a"), report.CauseEvicted, 0)
	big := changed(miss(line(2, "RUN b"), report.CauseInputChanged, 0), manyChanges(line(2, "RUN b"), maxListed)...)
	roots := foldMisses([]report.Miss{small, small, big, follows(miss(line(3, "RUN c"), report.CauseEarlierMiss, 0), 2), small})
	for _, tt := range []struct {
		room  int
		want  []string
		avoid string
	}{
		{10_000, []string{"first one: 4<", "**Line 2:**"}, "JSON report"},
		{400, []string{"first one: 4<", "- Only in the JSON report: 2 more.\n\n</details>"}, "**Line 2:**"},
		{0, []string{"Other misses that are only in the JSON report: 4.\n\n"}, "<details>"},
		{-5, []string{"Other misses that are only in the JSON report: 4.\n\n"}, "<details>"},
	} {
		got := otherMisses(roots, &report.Cache{}, tt.room)
		for _, want := range tt.want {
			if !strings.Contains(got, want) {
				t.Errorf("otherMisses() in %d bytes does not contain %q:\n%s", tt.room, want, got)
			}
		}
		if strings.Contains(got, tt.avoid) || len(got) > max(tt.room, 0)+noteBytes {
			t.Errorf("otherMisses() in %d bytes contains %q or is too long, at %d bytes:\n%s", tt.room, tt.avoid, len(got), got)
		}
	}
}

func TestStepPlaces(t *testing.T) {
	for _, tt := range []struct {
		start, end int
		want       string
	}{{4, 4, "line 4"}, {4, 6, "lines 4 to 6"}, {4, 0, "line 4"}, {0, 0, "a step with no line number"}, {-1, 3, "a step with no line number"}} {
		s := report.Step{}
		s.Lines.Start, s.Lines.End = tt.start, tt.end
		if got := where(s); got != tt.want {
			t.Errorf("where(%d, %d) = %q, want %q", tt.start, tt.end, got, tt.want)
		}
	}
}

func TestNegativeTimesAndCounts(t *testing.T) {
	r := compared(platformOf("p", -1, miss(line(1, "RUN a"), report.CauseNoCache, -5), follows(miss(line(2, "RUN b"), report.CauseEarlierMiss, -5), 0)))
	r.Cache.FailedImports, r.Cache.ImportMillis, r.Cache.ExportMillis = -1, -1, -1
	if got := render(t, r); strings.Contains(got, "-1") || strings.Contains(got, "-5") {
		t.Errorf("Markdown() shows a negative number:\n%s", got)
	}
}

func BenchmarkMarkdown(b *testing.B) {
	for _, n := range []int{100, 10_000} {
		misses := []report.Miss{miss(line(1, "RUN a"), report.CauseNoCache, 1)}
		for i := range n {
			misses = append(misses, follows(miss(line(i+2, "RUN b"), report.CauseEarlierMiss, 1), 0))
		}
		r := compared(platformOf("linux/amd64", 1, misses...))
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				markdown(r)
			}
		})
	}
}
