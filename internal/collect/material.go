package collect

import (
	"bytes"
	"encoding/json/jsontext"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// rawMaterial is one entry of a provenance's resolvedDependencies. digest is
// empty when the entry does not have exactly one digest that BuildKit could
// have written.
type rawMaterial struct {
	uri    string
	digest string
}

func (b *jsonBlobReader) readMaterial(j *jsonReader, p *rawProvenance) error {
	if b.materials == b.lim.materials {
		return &LimitError{What: "materials", Limit: int64(b.lim.materials)}
	}
	b.materials++
	var m rawMaterial
	digests := 0
	err := j.fields([]string{"uri", "digest"}, func(field int) error {
		if field == 0 {
			var err error
			m.uri, err = b.readMaterialURI(j)
			return err
		}
		return j.entries(func(name []byte) error {
			digests++
			if digests > 1 || len(name) > len("sha256") {
				m.digest = ""
				return j.skip()
			}
			algorithm := string(name)
			raw, err := j.readValue()
			if err != nil {
				return err
			}
			// A longer value is not copied: it is no digest, and can be as
			// large as the record.
			if raw.Kind() == jsontext.KindNull || (raw.Kind() == jsontext.KindString && len(raw) > maxDigestJSON) {
				return nil
			}
			value, err := j.unquote(raw)
			m.digest = materialDigest(algorithm, value)
			return err
		})
	})
	p.materials = append(p.materials, m)
	return err
}

// readMaterialURI counts a URI against its limit before it copies it.
func (b *jsonBlobReader) readMaterialURI(j *jsonReader) (string, error) {
	if j.peek() == jsontext.KindNull {
		return "", j.skip()
	}
	raw, err := j.readValue()
	if err != nil {
		return "", err
	}
	if len(raw) > b.lim.materialBytes-b.materialBytes {
		return "", &LimitError{What: "bytes of material URIs", Limit: int64(b.lim.materialBytes)}
	}
	b.materialBytes += len(raw)
	return j.unquote(raw)
}

const (
	sha1Prefix   = "sha1:"
	sha256Prefix = "sha256:"
	// maxDigestJSON is the length of a SHA-256 digest as a JSON string.
	maxDigestJSON = 64 + len(`""`)
)

var sha1Syntax = regexp.MustCompile(`^[0-9a-f]{40}$`)

// materialDigest returns a digest as <algorithm>:<hex>, or "" for anything
// but a SHA-256 digest or a SHA-1 commit. A step keeps it without redaction,
// so it must not be able to hold other text.
func materialDigest(algorithm, value string) string {
	switch {
	case algorithm == "sha256" && isSHA256Hex(value):
		return sha256Prefix + value
	case algorithm == "sha1" && sha1Syntax.MatchString(value):
		return sha1Prefix + value
	}
	return ""
}

// materialKey is what a source step and the material that records its
// download have in common. BuildKit masks the user information of a
// material's URL, so the key leaves it out.
type materialKey struct {
	git             bool
	host, path, ref string
}

// download is what a record says about one materialKey: the digest of its
// material, or "" when materials disagree, and the steps that have the key.
type download struct {
	digest string
	// commit is set when a material with this key has a SHA-1 digest, which
	// only a Git commit has.
	commit bool
	steps  []int
	// request is what the first of the steps asked for, and mixed is true
	// when another step asked for something else.
	request []byte
	mixed   bool
}

// linkMaterials sets the material of each step that downloads a file or
// fetches a Git repository. BuildKit records one material for all the steps
// that have the same URL without its user information, so a material that
// could belong to different downloads belongs to none: a step with no
// material is unknown, and one with the wrong material would be explained
// wrongly.
//
// It reads the URLs before redaction, which can turn two URLs into the same
// text, and keeps only the digests.
func linkMaterials(steps []step, materials []rawMaterial) {
	downloads := map[materialKey]*download{}
	add := func(k materialKey, digest string) {
		if d, ok := downloads[k]; !ok {
			downloads[k] = &download{digest: digest}
		} else if d.digest != digest {
			d.digest = ""
		}
		downloads[k].commit = downloads[k].commit || strings.HasPrefix(digest, sha1Prefix)
	}
	// shared holds the keys of each material that can be a file or a Git
	// commit.
	var shared [][2]materialKey
	for _, m := range materials {
		if strings.HasPrefix(m.uri, "pkg:") {
			continue
		}
		// Only its digest tells a Git repository from a file: BuildKit names a
		// commit sha1, or sha256 when it is 64 characters long
		// (digestSetForCommit in solver/llbsolver/provenance/predicate.go at
		// v0.34.0), and no file has a SHA-1 digest.
		isFile := !strings.HasPrefix(m.digest, sha1Prefix)
		if isFile {
			add(httpKey(m.uri), m.digest)
		}
		if k, ok := gitMaterialKey(m.uri); ok {
			add(k, m.digest)
			if isFile {
				shared = append(shared, [2]materialKey{httpKey(m.uri), k})
			}
		}
	}
	if len(downloads) == 0 {
		return
	}
	for i, st := range steps {
		k, request, ok := sourceKey(st.op)
		if !ok {
			continue
		}
		d, ok := downloads[k]
		if !ok {
			continue
		}
		if len(d.steps) == 0 {
			d.request = request
		}
		d.mixed = d.mixed || !bytes.Equal(d.request, request)
		d.steps = append(d.steps, i)
	}
	for _, keys := range shared {
		file, repo := downloads[keys[0]], downloads[keys[1]]
		if len(file.steps) == 0 || len(repo.steps) == 0 {
			continue
		}
		repo.digest = ""
		if !repo.commit {
			file.digest = ""
		}
	}
	for _, d := range downloads {
		if d.mixed {
			continue
		}
		for _, i := range d.steps {
			steps[i].material = d.digest
		}
	}
}

// sourceKey returns the key of a step that downloads a file or fetches a
// Git repository, and false for any other step. Two steps with the same key
// and the same request fetch the same content.
//
// BuildKit resolves each remote and ref of Git once in a build, whatever
// subdirectory or options a step has, unless git.fetchbycommit makes it fetch
// the commit in git.checksum instead (resolveMetadata in
// source/git/source.go at v0.34.0). Without that option, a checksum that does
// not match fails the build. A file's headers and secrets can change
// what the server returns, so its request is the whole definition.
//
// A definition that it cannot read has no key, and the snapshot reports what
// is wrong with it. An identifier over maxStringBytes, which redaction
// withholds, has none either.
func sourceKey(op jsontext.Value) (k materialKey, request []byte, ok bool) {
	if op == nil {
		return materialKey{}, nil, false
	}
	var identifier, fullURL, bundle, byCommit, checksum string
	j := newJSONReader(op)
	str := func(s *string) error {
		raw, err := j.readValue()
		if err != nil {
			return err
		}
		if len(raw) > maxStringBytes {
			return errNotValid
		}
		*s, err = j.unquote(raw)
		return err
	}
	err := j.fields([]string{"Op"}, func(int) error {
		return j.fields([]string{"source"}, func(int) error {
			return j.fields([]string{"identifier", "attrs"}, func(field int) error {
				if field == 0 {
					return str(&identifier)
				}
				attrs := []*string{&fullURL, &bundle, &byCommit, &checksum}
				return j.fields([]string{"git.fullurl", "git.bundle", "git.fetchbycommit", "git.checksum"}, func(field int) error {
					return str(attrs[field])
				})
			})
		})
	})
	if err != nil {
		return materialKey{}, nil, false
	}
	if strings.HasPrefix(identifier, "http://") || strings.HasPrefix(identifier, "https://") {
		return httpKey(identifier), op, true
	}
	if rest, isGit := strings.CutPrefix(identifier, "git://"); isGit {
		// The identifier is git://<host><path>#<ref>:<subdir>, with a path
		// and a ref that are not escaped (GitIdentifier.String in
		// source/git/identifier.go at v0.34.0).
		repo, fragment, _ := strings.Cut(rest, "#")
		ref, _, _ := strings.Cut(fragment, ":")
		host, p, _ := strings.Cut(repo, "/")
		if byCommit != "true" {
			checksum = ""
		}
		return gitKey(host, p, ref), []byte(strconv.Quote(fullURL) + strconv.Quote(bundle) + strconv.Quote(checksum)), true
	}
	return materialKey{}, nil, false
}

// httpKey returns the key of a downloaded file. BuildKit parses and formats
// the URL of a material (util/urlutil/redact.go at v0.34.0), which can
// change how it is escaped, so the key does the same.
func httpKey(address string) materialKey {
	if u, err := url.Parse(address); err == nil {
		u.User = nil
		address = u.String()
	}
	return materialKey{path: address}
}

// gitMaterialKey returns the key of a Git repository from the URL of its
// material: <remote>#<ref>, where the remote is a URL or has the SCP form
// user@host:path (GitIdentifier.Capture in source/git/identifier.go at
// v0.34.0). BuildKit escapes the path and the ref of the URL form only.
func gitMaterialKey(uri string) (materialKey, bool) {
	repo, ref, _ := strings.Cut(uri, "#")
	_, rest, isURL := strings.Cut(repo, "://")
	if !isURL {
		host, p, ok := strings.Cut(repo, ":")
		return gitKey(host, p, ref), ok
	}
	host, p, _ := strings.Cut(rest, "/")
	p, err := url.PathUnescape(p)
	if err != nil {
		return materialKey{}, false
	}
	if ref, err = url.PathUnescape(ref); err != nil {
		return materialKey{}, false
	}
	return gitKey(host, p, ref), true
}

func gitKey(host, repoPath, ref string) materialKey {
	host = host[strings.LastIndexByte(host, '@')+1:]
	return materialKey{git: true, host: strings.ToLower(host), path: path.Join("/", repoPath), ref: ref}
}
