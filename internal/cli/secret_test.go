package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// plant returns a copy of a build record in which every blob holds planted in
// place of old. Each blob is named by its digest, so it renames the blobs that
// change and updates what refers to them. A planted text of another length suits
// only a text that JSON blobs alone hold: the others store lengths.
func plant(t *testing.T, record, old, planted string) []byte {
	t.Helper()
	f, err := os.Open(filepath.Clean(record))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var headers []*tar.Header
	var files [][]byte
	for r := tar.NewReader(zr); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		headers, files = append(headers, h), append(files, data)
	}
	count := 0
	for i, data := range files {
		count += bytes.Count(data, []byte(old))
		data = bytes.ReplaceAll(data, []byte(old), []byte(planted))
		// The provenance holds the Dockerfile in base64.
		files[i] = regexp.MustCompile(`[A-Za-z0-9+/]{40,}={0,2}`).ReplaceAllFunc(data, func(text []byte) []byte {
			plain, err := base64.StdEncoding.DecodeString(string(text))
			if err != nil || !bytes.Contains(plain, []byte(old)) {
				return text
			}
			return []byte(base64.StdEncoding.EncodeToString(bytes.ReplaceAll(plain, []byte(old), []byte(planted))))
		})
	}
	if count == 0 {
		t.Fatalf("%s does not hold %q", record, old)
	}
	for renamed := true; renamed; {
		renamed = false
		for i, h := range headers {
			name := path.Base(h.Name)
			sum := sha256.Sum256(files[i])
			digest := hex.EncodeToString(sum[:])
			if h.Typeflag != tar.TypeReg || len(name) != len(digest) || name == digest {
				continue
			}
			renamed = true
			h.Name, h.Size = path.Join(path.Dir(h.Name), digest), int64(len(files[i]))
			size := regexp.MustCompile(`(` + name + `",\s*"size":\s*)\d+`)
			for j := range files {
				files[j] = size.ReplaceAll(files[j], fmt.Appendf(nil, "${1}%d", h.Size))
				files[j] = bytes.ReplaceAll(files[j], []byte(name), []byte(digest))
			}
		}
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	tw := tar.NewWriter(zw)
	for i, h := range headers {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(files[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func writeRecord(t *testing.T, data []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "record.dockerbuild")
	if err := os.WriteFile(name, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestCompareHidesAPlantedCredential(t *testing.T) {
	const secret = "hunter22"
	base, pr := labPair("remote-add")
	data := plant(t, pr, "localhost:8080/", "u:"+secret+"@h.x/")
	planted, broken := writeRecord(t, data), writeRecord(t, data[:len(data)/2])
	for _, f := range []string{"markdown", "json"} {
		var out bytes.Buffer
		stderr, err := execute(t, &out, "compare", "-f", f, base, planted)
		if err != nil {
			t.Fatalf("compare -f %s error = %v", f, err)
		}
		if !strings.Contains(out.String(), "h.x/tool.txt") {
			t.Errorf("compare -f %s does not show the line that holds the credential:\n%s", f, out.String())
		}
		if strings.Contains(out.String()+stderr, secret) {
			t.Errorf("compare -f %s shows the credential:\n%s%s", f, out.String(), stderr)
		}
		out.Reset()
		stderr, err = execute(t, &out, "compare", "-f", f, base, broken)
		if exitCode(err) != ExitNoInput || strings.Contains(out.String()+stderr+err.Error(), secret) {
			t.Errorf("compare -f %s of a broken record: error %v, output %q", f, err, out.String()+stderr)
		}
	}
}
