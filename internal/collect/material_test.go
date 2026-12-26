package collect

import (
	"encoding/json/jsontext"
	"errors"
	"net/url"
	"path"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

func downloadStep(identifier string, attrs map[string]string) testStep {
	source := map[string]any{"identifier": identifier}
	if attrs != nil {
		source["attrs"] = attrs
	}
	return testStep{op: map[string]any{"Op": map[string]any{"source": source}}}
}

func material(uri, algorithm, value string) map[string]any {
	return map[string]any{"uri": uri, "digest": map[string]string{algorithm: value}}
}

func TestLinkMaterials(t *testing.T) {
	const commit = "65f27de59d177e6f2f74da2b81f7a62c774c6446"
	file, other := hex64('1'), hex64('2')
	http := func(id string) testStep { return downloadStep(id, nil) }
	for _, tt := range []struct {
		name      string
		steps     []testStep
		materials []any
		want      []string
	}{
		{"file", []testStep{http("https://h/a")}, []any{material("https://h/a", "sha256", file)}, []string{"sha256:" + file}},
		{
			"two files",
			[]testStep{http("https://h/a"), http("https://h/b")},
			[]any{material("https://h/b", "sha256", other), material("https://h/a", "sha256", file)},
			[]string{"sha256:" + file, "sha256:" + other},
		},
		{
			"query is part of the URL",
			[]testStep{http("https://h/a?v=1"), http("https://h/a?v=2")},
			[]any{material("https://h/a?v=2", "sha256", file)},
			[]string{"", "sha256:" + file},
		},
		{"masked login", []testStep{http("https://me:pw@h/a")}, []any{material("https://xxxxx:xxxxx@h/a", "sha256", file)}, []string{"sha256:" + file}},
		{"URL that BuildKit escapes", []testStep{http("https://h/a b")}, []any{material("https://h/a%20b", "sha256", file)}, []string{"sha256:" + file}},
		{"URL that does not parse", []testStep{http("https://h/%zz")}, []any{material("https://h/%zz", "sha256", file)}, []string{"sha256:" + file}},
		{
			"one material for two logins",
			[]testStep{http("https://me:pw@h/a"), http("https://you:pw@h/a")},
			[]any{material("https://xxxxx:xxxxx@h/a", "sha256", file)},
			[]string{"", ""},
		},
		{
			"one material for two sets of attributes",
			[]testStep{http("https://h/a"), downloadStep("https://h/a", map[string]string{"http.header.accept": "x"})},
			[]any{material("https://h/a", "sha256", file)},
			[]string{"", ""},
		},
		{"two equal steps", []testStep{http("https://h/a"), http("https://h/a")}, []any{material("https://h/a", "sha256", file)}, []string{"sha256:" + file, "sha256:" + file}},
		{
			"two digests for one URL",
			[]testStep{http("https://h/a")},
			[]any{material("https://h/a", "sha256", file), material("https://h/a", "sha256", other), material("https://h/a", "sha256", file)},
			[]string{""},
		},
		{"no material", []testStep{http("https://h/a")}, []any{material("https://h/b", "sha256", file)}, []string{""}},
		{"no digest", []testStep{http("https://h/a")}, []any{map[string]any{"uri": "https://h/a"}}, []string{""}},
		{
			"commit and file digest",
			[]testStep{downloadStep("https://h/a", nil)},
			[]any{map[string]any{"uri": "https://h/a", "digest": map[string]string{"sha1": commit, "sha256": file}}},
			[]string{""},
		},
		{
			"null digest",
			[]testStep{downloadStep("https://h/a", nil)},
			[]any{map[string]any{"uri": "https://h/a", "digest": map[string]any{"sha256": nil}}},
			[]string{""},
		},
		{
			"two algorithms",
			[]testStep{http("https://h/a")},
			[]any{map[string]any{"uri": "https://h/a", "digest": map[string]string{"sha256": file, "sha512": other}}},
			[]string{""},
		},
		{"digest that is not one", []testStep{http("https://h/a")}, []any{material("https://h/a", "sha256", "a b")}, []string{""}},
		{"commit for a file", []testStep{http("https://h/a")}, []any{material("https://h/a", "sha1", commit)}, []string{""}},
		{
			"image and local context",
			[]testStep{http("docker-image://docker.io/library/alpine:3.22"), http("local://context")},
			[]any{material("pkg:docker/alpine@3.22", "sha256", file)},
			[]string{"", ""},
		},
		{"git over HTTPS", []testStep{http("git://h:8080/o/r.git#main")}, []any{material("https://h:8080/o/r.git#main", "sha1", commit)}, []string{"sha1:" + commit}},
		{"git with no ref", []testStep{http("git://h/o/r.git")}, []any{material("https://h/o/r.git", "sha1", commit)}, []string{"sha1:" + commit}},
		{"git subdirectory", []testStep{http("git://h/o/r.git#main:app")}, []any{material("https://h/o/r.git#main", "sha1", commit)}, []string{"sha1:" + commit}},
		{"git over SSH", []testStep{http("git://h/o/r.git#v1")}, []any{material("ssh://xxxxx@H/o/r.git#v1", "sha1", commit)}, []string{"sha1:" + commit}},
		{"git in SCP form", []testStep{http("git://h/o/r.git#v1")}, []any{material("git@h:o/r.git#v1", "sha1", commit)}, []string{"sha1:" + commit}},
		{"git path that is escaped", []testStep{http("git://h/o/a b.git#v1")}, []any{material("https://h/o/a%20b.git#v1", "sha1", commit)}, []string{"sha1:" + commit}},
		{"git path that does not unescape", []testStep{http("git://h/o/%zz.git#v1")}, []any{material("https://h/o/%zz.git#v1", "sha1", commit)}, []string{""}},
		{"git SHA-256 commit", []testStep{http("git://h/o/r.git#v1")}, []any{material("https://h/o/r.git#v1", "sha256", file)}, []string{"sha256:" + file}},
		{
			"file and git repository at one URL, with a material for one of them",
			[]testStep{http("https://h/o/r.git"), http("git://h/o/r.git")},
			[]any{material("https://h/o/r.git", "sha256", file)},
			[]string{"", ""},
		},
		{
			"two commits fetched under one git ref",
			[]testStep{
				downloadStep("git://h/o/r.git#main", map[string]string{"git.fetchbycommit": "true", "git.checksum": commit}),
				downloadStep("git://h/o/r.git#main", map[string]string{"git.fetchbycommit": "true", "git.checksum": strings.Repeat("a", 40)}),
			},
			[]any{material("https://h/o/r.git#main", "sha1", commit)},
			[]string{"", ""},
		},
		{
			"git ref with a checksum that BuildKit only verifies",
			[]testStep{downloadStep("git://h/o/r.git#main", nil), downloadStep("git://h/o/r.git#main", map[string]string{"git.checksum": commit})},
			[]any{material("https://h/o/r.git#main", "sha1", commit)},
			[]string{"sha1:" + commit, "sha1:" + commit},
		},
		{
			"git ref that BuildKit escapes",
			[]testStep{downloadStep("git://h/o/r.git#fix/#1-größe", nil)},
			[]any{material("https://h/o/r.git#fix/%231-gr%C3%B6%C3%9Fe", "sha1", commit)},
			[]string{"sha1:" + commit},
		},
		{
			"git ref in SCP form is not escaped",
			[]testStep{downloadStep("git://h/o/r.git#a%20b", nil)},
			[]any{material("git@h:o/r.git#a%20b", "sha1", commit)},
			[]string{"sha1:" + commit},
		},
		{"git ref that does not unescape", []testStep{downloadStep("git://h/o/r.git#%zz", nil)}, []any{material("https://h/o/r.git#%zz", "sha1", commit)}, []string{""}},
		{
			"two subdirectories of one git ref",
			[]testStep{downloadStep("git://h/o/r.git#main:a", nil), downloadStep("git://h/o/r.git#main:b", map[string]string{"git.keepgitdir": "true"})},
			[]any{material("https://h/o/r.git#main", "sha1", commit)},
			[]string{"sha1:" + commit, "sha1:" + commit},
		},
		{
			"one git ref through two remotes",
			[]testStep{downloadStep("git://h/o/r.git#main", map[string]string{"git.fullurl": "https://h/o/r.git"}), downloadStep("git://h/o/r.git#main", map[string]string{"git.fullurl": "ssh://git@h/o/r.git"})},
			[]any{material("https://h/o/r.git#main", "sha1", commit)},
			[]string{"", ""},
		},
		{
			"one git ref with and without a bundle",
			[]testStep{downloadStep("git://h/o/r.git#main", nil), downloadStep("git://h/o/r.git#main", map[string]string{"git.bundle": "oci-layout+blob://x"})},
			[]any{material("https://h/o/r.git#main", "sha1", commit)},
			[]string{"", ""},
		},
		{"digest of another algorithm", []testStep{downloadStep("https://h/a", nil)}, []any{material("https://h/a", "md5", hex64('1'))}, []string{""}},
		{"short digest", []testStep{downloadStep("https://h/a", nil)}, []any{material("https://h/a", "sha256", file[1:])}, []string{""}},
		{"long digest", []testStep{downloadStep("https://h/a", nil)}, []any{material("https://h/a", "sha256", file+"1")}, []string{""}},
		{"upper-case digest", []testStep{downloadStep("https://h/a", nil)}, []any{material("https://h/a", "sha256", hex64('A'))}, []string{""}},
		{"long commit", []testStep{downloadStep("git://h/r", nil)}, []any{material("https://h/r", "sha1", commit+"1")}, []string{""}},
		{"git of another ref", []testStep{http("git://h/o/r.git#v2")}, []any{material("https://h/o/r.git#v1", "sha1", commit)}, []string{""}},
		{"git of another host", []testStep{http("git://g/o/r.git#v1")}, []any{material("https://h/o/r.git#v1", "sha1", commit)}, []string{""}},
		{
			"git and a file with one URL",
			[]testStep{http("git://h/r"), http("https://h/r")},
			[]any{material("https://h/r", "sha1", commit), material("https://h/r", "sha256", file)},
			[]string{"", "sha256:" + file},
		},
		{
			"step definitions of other shapes",
			[]testStep{{op: nil}, {op: map[string]any{"Op": 1}}, runStep(), http("https://h/a")},
			[]any{material("https://h/a", "sha256", file)},
			[]string{"", "", "", "sha256:" + file},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for i := range tt.steps {
				tt.steps[i].id = string(rune('a' + i))
			}
			p := simpleParts(t)
			prov := testProvenance{platform: "linux/amd64", steps: tt.steps, materials: tt.materials}
			p.provenances = [][]byte{prov.json(t)}
			rec, err := p.archive(t).decode(t.Context(), testLimits())
			if err != nil {
				t.Fatalf("decode() error = %v", err)
			}
			var got []string
			for _, st := range rec.builds[0].steps {
				got = append(got, st.material)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("materials = %q, want %q", got, tt.want)
			}
		})
	}
}

func runStep() testStep { return testStep{op: execOp("true")} }

// TestSnapshotMaterials checks what the lab changed: the file behind the URL
// of a remote ADD, and the commit of a Git build context.
func TestSnapshotMaterials(t *testing.T) {
	of := func(scenario, name string) snapshot.Step {
		var found []snapshot.Step
		s := mustSnapshot(t, collectFixture(t, fixturePath(t, scenario, name)))
		for _, st := range s.Platforms[0].Steps {
			if st.SourceKind == snapshot.SourceHTTP || st.SourceKind == snapshot.SourceGit {
				found = append(found, st)
			}
		}
		if len(found) != 1 || found[0].Material.IsZero() {
			t.Fatalf("%s/%s downloads = %+v, want one with a material", scenario, name, found)
		}
		return found[0]
	}
	for _, scenario := range []string{"remote-add", "git-context-dockerignore"} {
		base := of(scenario, "base")
		pr := of(scenario, "pr")
		if base.Material == pr.Material {
			t.Errorf("%s has the same material in both builds", scenario)
		}
		if base.Fingerprints.Ancestor != pr.Fingerprints.Ancestor {
			t.Errorf("%s has another ancestor fingerprint, which must not cover the material", scenario)
		}
	}
}

// TestSnapshotMaterialHoldsNoURL checks that a linked download with a login
// and a signed query, which BuildKit does not mask in a material, puts no part
// of its URL in a snapshot.
func TestSnapshotMaterialHoldsNoURL(t *testing.T) {
	const signature = "q7Zk2mXv9LrT"
	address := "https://ci:" + signature + "@files.example/tool.tgz?X-Amz-Signature=" + signature
	step := downloadStep(address, nil)
	step.id = "step0"
	p := simpleParts(t)
	p.provenances = [][]byte{testProvenance{platform: "linux/amd64", steps: []testStep{step}, materials: []any{material(address, "sha256", hex64('1'))}}.json(t)}
	rec, err := p.archive(t).decode(t.Context(), testLimits())
	if err != nil {
		t.Fatal(err)
	}
	s := mustSnapshot(t, rec)
	if s.Platforms[0].Steps[0].Material.IsZero() {
		t.Error("the download has no material")
	}
	if got := string(mustJSON(t, s)); strings.Contains(got, signature) || strings.Contains(got, "files.example") {
		t.Errorf("snapshot holds the URL: %s", got)
	}
}

// TestSnapshotMaterialHoldsNoCredential checks a digest that is, or shares 8
// bytes with, the value of a credential. A step that loses its digest is withheld.
func TestSnapshotMaterialHoldsNoCredential(t *testing.T) {
	const digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for name, tt := range map[string]struct {
		token string
		want  bool
	}{
		"digest is the credential":   {digest, false},
		"digest shares a fragment":   {"ichnos-fake-89abcdef", false},
		"digest shares nothing with": {"ichnos-fake-token", true},
	} {
		t.Run(name, func(t *testing.T) {
			step := downloadStep("https://files.example/tool.tgz", nil)
			step.id = "step0"
			p := simpleParts(t)
			p.history = historyJSON(t, map[string]string{"build-arg:NPM_TOKEN": tt.token})
			p.provenances = [][]byte{testProvenance{platform: "linux/amd64", steps: []testStep{step}, materials: []any{material("https://files.example/tool.tgz", "sha256", digest)}}.json(t)}
			rec, err := p.archive(t).decode(t.Context(), testLimits())
			if err != nil {
				t.Fatal(err)
			}
			st := mustSnapshot(t, rec).Platforms[0].Steps[0]
			if got := !st.Material.IsZero(); got != tt.want {
				t.Errorf("the step has a material = %t, want %t", got, tt.want)
			}
			if st.Withheld == tt.want {
				t.Errorf("the step is withheld = %t, want %t", st.Withheld, !tt.want)
			}
		})
	}
}

// TestSnapshotMaterialNeedsADownload checks that a step whose URL redaction
// made unreadable has no material, because it no longer shows as a download.
func TestSnapshotMaterialNeedsADownload(t *testing.T) {
	const address = "https://files.example/tool.tgz"
	step := downloadStep(address, nil)
	step.id = "step0"
	p := simpleParts(t)
	// Redaction removes every 8 bytes that a URL shares with a credential,
	// and "https://" is 8 bytes.
	credential := address[:len("https://")] + "reg.example/"
	p.history = historyJSON(t, map[string]string{"build-arg:NPM_TOKEN": credential})
	p.provenances = [][]byte{testProvenance{platform: "linux/amd64", steps: []testStep{step}, materials: []any{material(address, "sha256", hex64('1'))}}.json(t)}
	rec, err := p.archive(t).decode(t.Context(), testLimits())
	if err != nil {
		t.Fatal(err)
	}
	if rec.builds[0].steps[0].material == "" {
		t.Fatal("the step was not linked, so this tests nothing")
	}
	s := mustSnapshot(t, rec)
	checkSnapshot(t, s)
	if st := s.Platforms[0].Steps[0]; st.SourceKind != snapshot.SourceOther || !st.Material.IsZero() {
		t.Errorf("source kind = %q, material = %v, want other and none", st.SourceKind, st.Material)
	}
}

func TestMaterialURILimit(t *testing.T) {
	prov := func(n int) []byte {
		uri := `{"uri":"` + strings.Repeat("a", n-2) + `"}`
		return []byte(`{"buildDefinition":{"resolvedDependencies":[` + uri + "," + uri + `]}}`)
	}
	lim := testLimits()
	lim.materialBytes = 200
	if _, err := readProvenance(lim, prov(100)); err != nil {
		t.Errorf("reading 200 bytes of URIs with a limit of 200 error = %v", err)
	}
	var le *LimitError
	if _, err := readProvenance(lim, prov(101)); !errors.As(err, &le) || le.What != "bytes of material URIs" {
		t.Errorf("reading 202 bytes of URIs with a limit of 200 error = %v, want a LimitError", err)
	}
}

// TestMaterialMemory checks that values which can be as large as the record are
// not copied.
func TestMaterialMemory(t *testing.T) {
	const size, most = 8 << 20, 1 << 20
	long := strings.Repeat("a", size)
	prov := []byte(`{"uri":"https://h/a","digest":{"sha256":"` + long + `"}}`)
	b := &jsonBlobReader{lim: testLimits()}
	var p rawProvenance
	if got := allocated(func() {
		if err := b.readMaterial(newJSONReader(prov), &p); err != nil {
			t.Error(err)
		}
	}); got > most {
		t.Errorf("reading a digest of %d bytes allocated %d bytes, want at most %d", size, got, most)
	}
	if len(p.materials) != 1 || p.materials[0].digest != "" {
		t.Error("a digest that is too long was kept")
	}
	op := jsontext.Value(`{"Op":{"source":{"identifier":"https://h/a","attrs":{"http.header.x":"` + long + `"}}}}`)
	if got := allocated(func() {
		if _, _, ok := sourceKey(op); !ok {
			t.Error("the download has no key")
		}
	}); got > most {
		t.Errorf("reading a definition of %d bytes allocated %d bytes, want at most %d", size, got, most)
	}
}

func TestSourceKeyIdentifierLimit(t *testing.T) {
	op := func(n int) jsontext.Value {
		const scheme = "https://"
		return jsontext.Value(`{"Op":{"source":{"identifier":"` + scheme + strings.Repeat("a", n-2-len(scheme)) + `"}}}`)
	}
	if _, _, ok := sourceKey(op(maxStringBytes)); !ok {
		t.Error("an identifier at the limit has no key")
	}
	if _, _, ok := sourceKey(op(maxStringBytes + 1)); ok {
		t.Error("an identifier over the limit has a key")
	}
}

// FuzzMaterialKeys checks that a download and its material always have the
// same key, after what BuildKit's RedactCredentials does to the URL of the
// material (util/urlutil/redact.go at v0.34.0).
func FuzzMaterialKeys(f *testing.F) {
	for _, s := range []string{"h/a", "me:pw@h/a b?x=1#y", "me@h/%zz", "h:80/%2f/..//a", "[::1]/a", "h/a?b=%zz", "o/r.git#fix/#1-größe", "o/a b.git#v1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		address := "https://" + s
		masked := address
		if u, err := url.Parse(address); err == nil {
			if u.User != nil {
				u.User = url.UserPassword("xxxxx", "xxxxx")
			}
			masked = u.String()
		}
		if got, want := httpKey(masked), httpKey(address); got != want {
			t.Errorf("httpKey(%q) = %+v, want %+v as for %q", masked, got, want, address)
		}

		// A repository path with a "#", and a ref with a ":", are read as
		// something else by BuildKit too.
		repo, ref, _ := strings.Cut(s, "#")
		ref = strings.ReplaceAll(ref, ":", "")
		repo = path.Join("/", repo)
		op := mustJSON(t, downloadStep("git://h:80"+repo+"#"+ref, nil).op)
		want, _, ok := sourceKey(op)
		if !ok {
			return
		}
		uri := (&url.URL{Scheme: "https", User: url.User("xxxxx"), Host: "h:80", Path: repo}).String() + "#" + ref
		if u, err := url.Parse(uri); err == nil {
			uri = u.String()
		}
		// url.Parse decodes a ref that is already escaped, so only a ref
		// without a "%" has to match.
		if got, ok := gitMaterialKey(uri); !strings.Contains(ref, "%") && utf8.ValidString(s) && (!ok || got != want) {
			t.Errorf("gitMaterialKey(%q) = %+v, %v, want %+v", uri, got, ok, want)
		}
		if scp, ok := gitMaterialKey("git@h:80" + repo + "#" + ref); ok && scp == want {
			t.Errorf("a repository on port 80 has the key of an SCP path: %+v", scp)
		}
	})
}
