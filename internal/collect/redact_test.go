package collect

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

func mustRedact(tb testing.TB, r *Record) redacted {
	tb.Helper()
	out, err := redact(tb.Context(), r)
	if err != nil {
		tb.Fatalf("redact() error = %v", err)
	}
	return out
}

// opJSON encodes a step definition for a test Record. A nil map is a step
// with no definition.
func opJSON(tb testing.TB, op map[string]any) jsontext.Value {
	tb.Helper()
	if op == nil {
		return nil
	}
	return jsontext.Value(mustJSON(tb, op))
}

// opTree decodes a step definition, with numbers as json.Number.
func opTree(tb testing.TB, op jsontext.Value) any {
	tb.Helper()
	if op == nil {
		return nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(op))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		tb.Fatalf("step definition %s is not valid JSON: %v", op, err)
	}
	return v
}

// opText returns a step definition as JSON, then each of its names and
// strings unescaped, then the text of each base64 string, so that a value
// shows up in a dump however the definition encodes it.
func opText(op jsontext.Value) string {
	var v any
	if err := json.Unmarshal(op, &v); err != nil {
		return string(op) + "\n"
	}
	return string(op) + "\n" + treeText(v)
}

func treeText(v any) string {
	var sb strings.Builder
	switch t := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(t)) {
			sb.WriteString(k + "\n" + treeText(t[k]))
		}
	case []any:
		for _, x := range t {
			sb.WriteString(treeText(x))
		}
	case string:
		sb.WriteString(t + "\n")
		if b, err := base64.StdEncoding.DecodeString(t); err == nil {
			sb.Write(b)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func dumpRecord(r *Record) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%#v\n%#v\n%#v\n", r.attrs, r.vertices, r.builds)
	for _, b := range r.builds {
		for _, s := range b.steps {
			sb.WriteString(opText(s.op))
		}
	}
	return sb.String()
}

func dumpRedacted(x redacted) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%#v\n", x)
	for _, b := range x.builds {
		for _, s := range b.steps {
			sb.WriteString(opText(s.op))
		}
	}
	return sb.String()
}

func redactedEqual(a, b redacted) bool { return reflect.DeepEqual(a, b) }

// child returns m[key] as an object, and adds an empty one when it is
// missing.
func child(m map[string]any, key string) map[string]any {
	c, ok := m[key].(map[string]any)
	if !ok {
		c = map[string]any{}
		m[key] = c
	}
	return c
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// dig returns the value at path in an op tree, where a string is an object
// key and an int is a list index.
func dig(tb testing.TB, v any, path ...any) any {
	tb.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				tb.Fatalf("no object for key %q in %v", k, path)
			}
			v = m[k]
		case int:
			l, ok := v.([]any)
			if !ok || k >= len(l) {
				tb.Fatalf("no list item %d in %v", k, path)
			}
			v = l[k]
		}
	}
	return v
}

func (b *bundle) editHistory(edit func(map[string]any)) { b.editJSON(b.configHex(), edit) }

func (b *bundle) editAttrs(edit func(map[string]any)) {
	b.editHistory(func(h map[string]any) { edit(child(h, "FrontendAttrs")) })
}

func (b *bundle) editProvenance(edit func(map[string]any)) {
	b.editJSON(b.layerHex(mediaTypeInToto), edit)
}

// editOps calls edit on the body of every step whose op has kind, such as
// "exec", "file" or "source".
func (b *bundle) editOps(kind string, edit func(map[string]any)) {
	b.t.Helper()
	found := false
	b.editProvenance(func(p map[string]any) {
		defs, _ := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")["llbDefinition"].([]any)
		for _, d := range defs {
			op := child(child(asMap(d), "op"), "Op")
			if body, ok := op[kind].(map[string]any); ok {
				edit(body)
				found = true
			}
		}
	})
	if !found {
		b.t.Fatalf("fixture has no %s step", kind)
	}
}

// addFileAction adds an action to the first step that has file actions.
func (b *bundle) addFileAction(action map[string]any) {
	b.t.Helper()
	added := false
	b.editOps("file", func(op map[string]any) {
		if added {
			return
		}
		actions, _ := op["actions"].([]any)
		op["actions"] = append(actions, map[string]any{"Action": action, "input": -1, "output": -1, "secondaryInput": -1})
		added = true
	})
}

func metadata(p map[string]any) map[string]any {
	return child(child(child(p, "runDetails"), "metadata"), "buildkit_metadata")
}

func (b *bundle) editDockerfile(edit func(string) string) {
	b.editProvenance(func(p map[string]any) {
		infos, _ := child(metadata(p), "source")["infos"].([]any)
		info := asMap(infos[0])
		data, _ := info["data"].(string)
		text, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			b.t.Fatal(err)
		}
		info["data"] = base64.StdEncoding.EncodeToString([]byte(edit(string(text))))
	})
}

// continueLastStep adds text to the last line of the Dockerfile, and a range
// for each of the lines that this adds, as BuildKit writes them.
func (b *bundle) continueLastStep(text string) {
	last := 0
	b.editDockerfile(func(s string) string {
		last = strings.Count(s, "\n")
		return strings.TrimSuffix(s, "\n") + text
	})
	b.editProvenance(func(p map[string]any) {
		for _, l := range asMap(child(metadata(p), "source")["locations"]) {
			for _, loc := range asList(asMap(l)["locations"]) {
				ranges := asList(asMap(loc)["ranges"])
				if len(ranges) != 1 || fmt.Sprint(child(asMap(ranges[0]), "end")["line"]) != fmt.Sprint(last) {
					continue
				}
				for i := range strings.Count(text, "\n") - 1 {
					at := map[string]any{"line": last + 1 + i}
					ranges = append(ranges, map[string]any{"start": at, "end": at})
				}
				asMap(loc)["ranges"] = ranges
			}
		}
	})
}

func (b *bundle) appendStatus(data []byte) {
	hex := b.layerHex(mediaTypeStatus)
	b.setBlob(hex, concat(b.blob(hex), data))
}

func (b *bundle) setLayer(mediaType string, data []byte) {
	b.setBlob(b.layerHex(mediaType), data)
}

// rawText is every byte of the record, with the Dockerfile text of each
// provenance decoded from base64.
func (b *bundle) rawText() string {
	var sb strings.Builder
	for _, name := range b.order {
		sb.Write(b.files[name])
	}
	for _, l := range b.layers() {
		if l["mediaType"] != mediaTypeInToto {
			continue
		}
		var p struct {
			RunDetails struct {
				Metadata struct {
					BuildKitMetadata struct {
						Source struct {
							Infos []struct {
								Data []byte `json:"data"`
							} `json:"infos"`
						} `json:"source"`
					} `json:"buildkit_metadata"`
				} `json:"metadata"`
			} `json:"runDetails"`
		}
		if json.Unmarshal(b.blob(digestHex(l["digest"])), &p) == nil {
			for _, info := range p.RunDetails.Metadata.BuildKitMetadata.Source.Infos {
				sb.Write(info.Data)
			}
		}
	}
	return sb.String()
}

// plantPattern makes secret the value of a credential build argument, and
// adds pattern to the .dockerignore patterns of the main build context,
// encoded as BuildKit encodes them, with encoding/json, which escapes &, <,
// > and quotes.
func plantPattern(tb testing.TB, b *bundle, secret, pattern string) {
	tb.Helper()
	b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = secret })
	b.editOps("source", func(op map[string]any) {
		if op["identifier"] == "local://context" {
			child(op, "attrs")["local.excludepatterns"] = string(mustJSON(tb, []string{"*.log", pattern}))
		}
	})
}

func TestPlantedSecrets(t *testing.T) {
	fixture := fixturePath(t, "control", "pr")
	tests := []struct {
		site    string
		decoded bool
		plant   func(b *bundle, v string)
	}{
		{"history build-arg", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v })
		}},
		{"history cache-imports attribute", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["cache-imports"] = `[{"Type":"gha","Attrs":{"token":"` + v + `","url":"https://cache.example/"}}]`
			})
		}},
		{"history cache-imports URL", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["cache-imports"] = `[{"Type":"registry","Attrs":{"ref":"https://user:` + v + `@registry.example/cache"}}]`
			})
		}},
		{"history malformed cache-imports", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["cache-imports"] = "[" + v })
		}},
		{"history label", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["label:org.example.note"] = v })
		}},
		{"history vcs:source", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["vcs:source"] = "https://user:" + v + "@git.example/org/repo.git" })
		}},
		{"history unknown attribute", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["ichnos-test-attribute"] = v })
		}},
		{"history ExporterResponse", false, func(b *bundle, v string) {
			b.editHistory(func(h map[string]any) { child(h, "ExporterResponse")["containerimage.config"] = v })
		}},
		{"history Exporters", false, func(b *bundle, v string) {
			b.editHistory(func(h map[string]any) {
				h["Exporters"] = []any{map[string]any{"Type": "image", "Attrs": map[string]any{"name": "registry.example/" + v}}}
			})
		}},
		{"history localState", false, func(b *bundle, v string) {
			b.editHistory(func(h map[string]any) { child(h, "localState")["LocalPath"] = "/home/" + v })
		}},
		{"history Ref", false, func(b *bundle, v string) {
			b.editHistory(func(h map[string]any) { h["Ref"] = v })
		}},
		{"history error", false, func(b *bundle, v string) {
			b.editHistory(func(h map[string]any) { h["error"] = map[string]any{"code": 2, "message": "failed: " + v} })
		}},
		{"status vertex name", false, func(b *bundle, v string) {
			b.appendStatus(vertices(update{digest: digestOf('7'), name: "[1/1] RUN echo " + v}))
		}},
		{"status vertex error", false, func(b *bundle, v string) {
			b.appendStatus(vertices(update{digest: digestOf('7'), err: "failed: " + v}))
		}},
		{"status vertex digest", true, func(b *bundle, v string) {
			b.appendStatus(vertices(update{digest: "sha256:" + v}))
		}},
		{"status statuses", false, func(b *bundle, v string) {
			b.appendStatus(frame(pbBytes(nil, 2, concat(pbString(nil, 1, v), pbString(nil, 2, digestOf('7')), pbString(nil, 3, v)))))
		}},
		{"status logs", false, func(b *bundle, v string) {
			b.appendStatus(frame(pbBytes(nil, 3, concat(pbString(nil, 1, digestOf('7')), pbString(nil, 4, v)))))
		}},
		{"status warnings", false, func(b *bundle, v string) {
			b.appendStatus(frame(pbBytes(nil, 4, concat(pbString(nil, 1, digestOf('7')), pbString(nil, 3, v)))))
		}},
		{"provenance env", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				meta := child(op, "meta")
				env, _ := meta["env"].([]any)
				meta["env"] = append(env, "API_TOKEN="+v)
			})
		}},
		{"provenance args", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				child(op, "meta")["args"] = []any{"/bin/sh", "-c", "API_TOKEN=" + v + " ./deploy"}
			})
		}},
		{"provenance proxy_env", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				child(op, "meta")["proxy_env"] = map[string]any{"http_proxy": "http://user:" + v + "@proxy.example:3128"}
			})
		}},
		{"provenance proxy_env with no scheme", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				meta := child(op, "meta")
				meta["proxy_env"] = map[string]any{"https_proxy": "user:" + v + "@proxy.example:3128"}
				env, _ := meta["env"].([]any)
				meta["env"] = append(env, "HTTPS_PROXY=user:"+v+"@proxy.example:3128")
			})
			b.editAttrs(func(a map[string]any) { a["build-arg:HTTPS_PROXY"] = "user:" + v + "@proxy.example:3128" })
		}},
		{"provenance source identifier", true, func(b *bundle, v string) {
			b.editOps("source", func(op map[string]any) { op["identifier"] = "https://user:" + v + "@files.example/app.tgz" })
		}},
		{"provenance http.header", true, func(b *bundle, v string) {
			b.editOps("source", func(op map[string]any) { child(op, "attrs")["http.header.Authorization"] = "Bearer " + v })
		}},
		{"provenance git.fullurl", true, func(b *bundle, v string) {
			b.editOps("source", func(op map[string]any) {
				child(op, "attrs")["git.fullurl"] = "https://user:" + v + "@git.example/repo.git"
			})
		}},
		{"provenance COPY src", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v })
			copied := false
			b.editOps("file", func(op map[string]any) {
				actions, _ := op["actions"].([]any)
				for _, a := range actions {
					if c, ok := child(a.(map[string]any), "Action")["copy"].(map[string]any); ok {
						c["src"] = "/" + v + ".txt"
						copied = true
					}
				}
			})
			if !copied {
				t.Fatal("fixture has no COPY step")
			}
		}},
		{"provenance RUN mount selector", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v })
			mounted := false
			b.editProvenance(func(p map[string]any) {
				defs, _ := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")["llbDefinition"].([]any)
				context := ""
				for _, d := range defs {
					op, _ := asMap(d)["op"].(map[string]any)
					ops, _ := op["Op"].(map[string]any)
					if src, ok := ops["source"].(map[string]any); ok && src["identifier"] == "local://context" {
						context, _ = asMap(d)["id"].(string)
					}
				}
				for _, d := range defs {
					def := asMap(d)
					op, _ := def["op"].(map[string]any)
					ops, _ := op["Op"].(map[string]any)
					exec, ok := ops["exec"].(map[string]any)
					if !ok || mounted || context == "" {
						continue
					}
					inputs, _ := def["inputs"].([]any)
					def["inputs"] = append(inputs, context+":0")
					mounts, _ := exec["mounts"].([]any)
					exec["mounts"] = append(mounts, map[string]any{"input": len(inputs), "selector": "/" + v + ".txt", "dest": "/mnt", "output": -1, "readonly": true})
					mounted = true
				}
			})
			if !mounted {
				t.Fatal("fixture has no RUN step and build context")
			}
		}},
		{"provenance heredoc with a build argument", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:NPM_TOKEN"] = v })
			b.addFileAction(map[string]any{"mkfile": map[string]any{
				"path": "/root/.npmrc", "mode": 384,
				"data": base64.StdEncoding.EncodeToString([]byte("//registry.npmjs.org/:token-from-argument " + v + "\n")),
			}})
		}},
		{"provenance args with a header", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				child(op, "meta")["args"] = []any{"/bin/sh", "-c", `curl -H "Authorization: Bearer ` + v + `" https://api.example/`}
			})
		}},
		{"provenance args with an option", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				child(op, "meta")["args"] = []any{"docker", "login", "-u", "ci", "--password", v, "registry.example"}
			})
		}},
		{"provenance args with a password option in a command", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				child(op, "meta")["args"] = []any{"/bin/sh", "-c", "docker login -u ci --password " + v + " registry.example"}
			})
		}},
		{"provenance args with curl -u", true, func(b *bundle, v string) {
			b.editOps("exec", func(op map[string]any) {
				child(op, "meta")["args"] = []any{"/bin/sh", "-c", "curl -u ci:" + v + " -o f https://repo.example/f"}
			})
		}},
		{"provenance heredoc with YAML", true, func(b *bundle, v string) {
			b.addFileAction(map[string]any{"mkfile": map[string]any{
				"path": "/app/config.yaml", "mode": 384,
				"data": base64.StdEncoding.EncodeToString([]byte("db:\n  user: app\n  password: " + v + "\n")),
			}})
		}},
		{"provenance heredoc with INI", true, func(b *bundle, v string) {
			b.addFileAction(map[string]any{"mkfile": map[string]any{
				"path": "/root/.pypirc", "mode": 384,
				"data": base64.StdEncoding.EncodeToString([]byte("[pypi]\nusername = __token__\npassword = " + v + "\n")),
			}})
		}},
		{"provenance Dockerfile text with a header", true, func(b *bundle, v string) {
			b.editDockerfile(func(s string) string {
				return strings.Replace(s, "RUN wc -c", `RUN curl -H 'PRIVATE-TOKEN: `+v+`' https://gitlab.example/ && wc -c`, 1)
			})
		}},
		{"provenance heredoc with an assignment", true, func(b *bundle, v string) {
			b.addFileAction(map[string]any{"mkfile": map[string]any{
				"path": "/run.sh", "mode": 493,
				"data": base64.StdEncoding.EncodeToString([]byte("#!/bin/sh\nexport API_TOKEN=" + v + "\n")),
			}})
		}},
		{"provenance nested build definition", true, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				config := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")
				defs, _ := config["llbDefinition"].([]any)
				config["llbDefinition"] = append(defs, map[string]any{"id": "nested", "op": map[string]any{"Op": map[string]any{
					"build": map[string]any{"def": map[string]any{"def": []any{base64.StdEncoding.EncodeToString([]byte("binary llb " + v))}}},
				}}})
			})
		}},
		{"provenance Dockerfile text", true, func(b *bundle, v string) {
			b.editDockerfile(func(s string) string {
				return strings.Replace(s, "RUN wc -c", "RUN API_TOKEN="+v+" wc -c", 1)
			})
		}},
		{"provenance Dockerfile continuation line", true, func(b *bundle, v string) {
			lines := 0
			b.editDockerfile(func(s string) string {
				lines = strings.Count(s, "\n")
				return strings.TrimSuffix(s, "\n") + " \\\n    && export API_TOKEN=" + v + "\n"
			})
			b.editProvenance(func(p map[string]any) {
				for _, l := range asMap(child(metadata(p), "source")["locations"]) {
					for _, loc := range asList(asMap(l)["locations"]) {
						for _, r := range asList(asMap(loc)["ranges"]) {
							end := child(asMap(r), "end")
							if fmt.Sprint(end["line"]) == fmt.Sprint(lines) {
								end["line"] = lines + 1
							}
						}
					}
				}
			})
		}},
		{"provenance Dockerfile credential over several lines", true, func(b *bundle, v string) {
			b.continueLastStep(" \\\n # why\n && tool --pass\\\nword \\ \n\n" + v + " make\n")
		}},
		{"provenance Dockerfile here-document", false, func(b *bundle, v string) {
			b.continueLastStep(" && cat <<EOF\npassword: |\n  " + v + "\nEOF\n")
		}},
		{"provenance Dockerfile line outside any step", false, func(b *bundle, v string) {
			b.editDockerfile(func(s string) string { return s + "# " + v + "\n" })
		}},
		{"provenance infos llbDefinition", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				infos, _ := child(metadata(p), "source")["infos"].([]any)
				asMap(infos[0])["llbDefinition"] = []any{map[string]any{"id": "step0", "op": map[string]any{
					"Op": map[string]any{"source": map[string]any{"identifier": "https://user:" + v + "@example.invalid/"}},
				}}}
			})
		}},
		{"provenance externalParameters", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				child(child(child(p, "buildDefinition"), "externalParameters"), "request")["args"] = map[string]any{"build-arg:API_TOKEN": v}
			})
		}},
		{"provenance resolvedDependencies", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				child(p, "buildDefinition")["resolvedDependencies"] = []any{map[string]any{"uri": "https://user:" + v + "@example.invalid/x"}}
			})
		}},
		{"provenance linked material", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				address := "https://user:" + v + "@files.example/x?sig=" + v
				config := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")
				config["llbDefinition"] = append(asList(config["llbDefinition"]), map[string]any{
					"id": "download", "op": map[string]any{"Op": map[string]any{"source": map[string]any{"identifier": address}}},
				})
				child(p, "buildDefinition")["resolvedDependencies"] = []any{map[string]any{"uri": address, "digest": map[string]any{"sha256": hex64('1')}}}
			})
		}},
		{"provenance material digest", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				config := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")
				config["llbDefinition"] = append(asList(config["llbDefinition"]), map[string]any{
					"id": "download", "op": map[string]any{"Op": map[string]any{"source": map[string]any{"identifier": "https://files.example/x"}}},
				})
				child(p, "buildDefinition")["resolvedDependencies"] = []any{map[string]any{"uri": "https://files.example/x", "digest": map[string]any{"sha256": v}}}
			})
		}},
		{"provenance github_event_payload", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				child(child(p, "buildDefinition"), "internalParameters")["github_event_payload"] = map[string]any{
					"pusher": map[string]any{"email": v + "@example.invalid"},
				}
			})
		}},
		{"provenance buildkit_metadata.vcs", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				metadata(p)["vcs"] = map[string]any{"source": "https://user:" + v + "@example.invalid/repo"}
			})
		}},
		{"provenance proxy uri", false, func(b *bundle, v string) {
			b.editProvenance(func(p map[string]any) {
				metadata(p)["network"] = map[string]any{"proxy": map[string]any{"incomplete": []any{map[string]any{"uri": "https://user:" + v + "@example.invalid/"}}}}
			})
		}},
		{"trace url.full", false, func(b *bundle, v string) {
			b.setLayer("application/vnd.buildkit.otlp.json.v0", []byte(`{"url.full":"https://cdn.example/layer?Signature=`+v+`"}`))
		}},
		{"trace authorization", false, func(b *bundle, v string) {
			b.setLayer("application/vnd.buildkit.otlp.json.v0", []byte(`{"http.request.header.authorization":"Bearer `+v+`"}`))
		}},
		{"result manifest", false, func(b *bundle, v string) {
			b.setLayer("application/json", []byte(`{"annotations":{"note":"`+v+`"}}`))
		}},
		{"SBOM", false, func(b *bundle, v string) {
			b.addLayer(mediaTypeInToto, map[string]string{annotationPredicateType: "https://spdx.dev/Document"}, []byte(`{"name":"`+v+`"}`))
		}},
		{"external error blob", false, func(b *bundle, v string) {
			data := []byte("rpc status: " + v)
			b.addLayer("application/vnd.googeapis.google.rpc.status+proto", nil, data)
			b.editHistory(func(h map[string]any) {
				h["externalError"] = map[string]any{"media_type": "application/vnd.googeapis.google.rpc.status+proto", "size": len(data)}
			})
		}},
		{"history vcs:localdir name", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["build-arg:API_TOKEN"] = v
				a["vcs:localdir:"+v] = "app"
			})
		}},
		{"history vcs:localdir of a credential-named context", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["vcs:localdir:API_TOKEN"] = "dir-" + v })
			b.editOps("source", func(op map[string]any) {
				if op["identifier"] == "local://context" {
					op["identifier"] = "local://API_TOKEN"
				}
			})
		}},
		{"history vcs:localdir directory", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["build-arg:API_TOKEN"] = v
				a["vcs:localdir:context"] = "services/" + v
			})
		}},
		{"history no-cache", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["build-arg:API_TOKEN"] = v
				a["no-cache"] = "stage-" + v
			})
		}},
		{"history vcs:revision", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["build-arg:API_TOKEN"] = v
				a["vcs:revision"] = v
			})
		}},
		{"provenance local context name", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v })
			b.editOps("source", func(op map[string]any) {
				if op["identifier"] == "local://context" {
					op["identifier"] = "local://" + v
				}
			})
		}},
		{"provenance builderPlatform", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["build-arg:API_TOKEN"] = v
				delete(a, "platform")
			})
			b.editProvenance(func(p map[string]any) {
				internal := child(child(p, "buildDefinition"), "internalParameters")
				delete(internal, "targetPlatform")
				internal["builderPlatform"] = "linux/" + v
			})
		}},
		{"history platform attribute", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) {
				a["build-arg:API_TOKEN"] = v
				a["platform"] = "linux/" + v
			})
			b.editProvenance(func(p map[string]any) {
				delete(child(child(p, "buildDefinition"), "internalParameters"), "targetPlatform")
			})
		}},
		{"history result platform", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v })
			b.editProvenance(func(p map[string]any) {
				delete(child(child(p, "buildDefinition"), "internalParameters"), "targetPlatform")
			})
			b.editHistory(func(h map[string]any) {
				h["Results"] = map[string]any{"linux/" + v: map[string]any{
					"Attestations": []any{map[string]any{"digest": "sha256:" + b.layerHex(mediaTypeInToto)}},
				}}
			})
		}},
		{"provenance targetPlatform", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v })
			b.editProvenance(func(p map[string]any) {
				child(child(p, "buildDefinition"), "internalParameters")["targetPlatform"] = "linux/" + v
			})
		}},
		{"provenance environment variable name", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v })
			b.editOps("exec", func(op map[string]any) {
				meta := child(op, "meta")
				env, _ := meta["env"].([]any)
				meta["env"] = append(env, v+"_MODE=fast")
			})
		}},
		{"provenance .dockerignore pattern", true, func(b *bundle, v string) {
			plantPattern(t, b, v, v)
		}},
		{"provenance .dockerignore pattern with an escaped &", true, func(b *bundle, v string) {
			plantPattern(t, b, v+"&q", v+"&q")
		}},
		{"provenance .dockerignore pattern with an escaped quote", true, func(b *bundle, v string) {
			plantPattern(t, b, v+`"q`, v+`"q`)
		}},
		{"provenance secret split across two .dockerignore patterns", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v + `","` + v + "x" })
			b.editOps("source", func(op map[string]any) {
				if op["identifier"] == "local://context" {
					child(op, "attrs")["local.excludepatterns"] = string(mustJSON(t, []string{v, v + "x"}))
				}
			})
		}},
		{"provenance followpaths with an escaped &", true, func(b *bundle, v string) {
			b.editAttrs(func(a map[string]any) { a["build-arg:API_TOKEN"] = v + "&q" })
			b.editOps("source", func(op map[string]any) {
				if op["identifier"] == "local://context" {
					child(op, "attrs")["local.followpaths"] = string(mustJSON(t, []string{"app.txt", v + "&q"}))
				}
			})
		}},
	}
	platformSites := []string{
		"provenance builderPlatform", "history platform attribute", "history result platform", "provenance targetPlatform",
	}
	seen := map[string]bool{}
	collectPlanted := func(t *testing.T, plant func(*bundle, string), value string) (*bundle, *Record) {
		t.Helper()
		b := loadBundle(t, fixture)
		plant(b, value)
		path := filepath.Join(t.TempDir(), "planted.dockerbuild")
		b.write(t, path)
		rec, err := NewBundleCollector().Collect(t.Context(), Source{Path: path})
		if err != nil {
			t.Fatalf("Collect() error = %v", err)
		}
		return b, rec
	}
	for i, tt := range tests {
		t.Run(tt.site, func(t *testing.T) {
			// Two secrets that differ in one digit must give the same
			// snapshot, or a fingerprint covers what redaction left of one.
			value, other := fmt.Sprintf("ichnos-fake-secret-%02d-1", i), fmt.Sprintf("ichnos-fake-secret-%02d-2", i)
			if seen[value] {
				t.Fatalf("value %q is not distinct", value)
			}
			seen[value] = true
			b, rec := collectPlanted(t, tt.plant, value)
			if slices.Contains(platformSites, tt.site) && rec.builds[0].platform != "linux/"+value {
				t.Fatalf("platform = %q, want the planted value", rec.builds[0].platform)
			}
			_, otherRec := collectPlanted(t, tt.plant, other)
			if got, want := mustJSON(t, mustSnapshot(t, rec)), mustJSON(t, mustSnapshot(t, otherRec)); !bytes.Equal(got, want) {
				t.Errorf("snapshots of two secrets differ:\n%s\n%s", got, want)
			}
			if tt.decoded {
				if !strings.Contains(dumpRecord(rec), value) {
					t.Fatalf("the planted value did not reach the Record")
				}
			} else if !strings.Contains(b.rawText(), value) {
				t.Fatalf("the planted value is not in the raw record")
			}

			outputs := map[string]string{
				"redacted":      dumpRedacted(mustRedact(t, rec)),
				"snapshot JSON": string(mustJSON(t, mustSnapshot(t, rec))),
			}
			for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
				outputs["Record "+verb] = fmt.Sprintf(verb, rec)
				outputs["*Record "+verb] = fmt.Sprintf(verb, *rec)
			}
			var text, js bytes.Buffer
			slog.New(slog.NewTextHandler(&text, nil)).Info("collected", "record", rec, "value", *rec)
			slog.New(slog.NewJSONHandler(&js, nil)).Info("collected", "record", rec, "value", *rec)
			outputs["slog text"], outputs["slog JSON"] = text.String(), js.String()

			for name, out := range outputs {
				for form, encoded := range map[string]string{
					"plain":       value,
					"base64":      base64.StdEncoding.EncodeToString([]byte(value)),
					"URL-encoded": url.QueryEscape(value),
				} {
					if strings.Contains(out, encoded) {
						t.Errorf("%s holds the %s value", name, form)
					}
				}
			}
			for _, name := range []string{"redacted", "snapshot JSON"} {
				for i := 0; i+fragmentBytes <= len(value); i++ {
					if strings.Contains(outputs[name], value[i:i+fragmentBytes]) {
						t.Errorf("%s holds %q of the value", name, value[i:i+fragmentBytes])
					}
				}
			}
		})
	}
}

// TestPlantedSecretsInErrors plants values where they make the collector
// fail, and checks that no error holds them.
func TestPlantedSecretsInErrors(t *testing.T) {
	const value = "ichnos-fake-secret-error"
	tests := map[string]func(b *bundle){
		"non-string attribute": func(b *bundle) {
			b.editAttrs(func(a map[string]any) { a["build-arg:"+value] = 5 })
		},
		"provenance syntax": func(b *bundle) {
			b.setLayer(mediaTypeInToto, []byte(`{"buildDefinition": `+value+`}`))
		},
		"op type": func(b *bundle) {
			b.editProvenance(func(p map[string]any) {
				defs, _ := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")["llbDefinition"].([]any)
				asMap(defs[0])["op"] = value
			})
		},
		"location type": func(b *bundle) {
			b.editProvenance(func(p map[string]any) {
				child(metadata(p), "source")["locations"] = map[string]any{"step0": value}
			})
		},
		"bad step reference": func(b *bundle) {
			b.editProvenance(func(p map[string]any) {
				child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")["digestMapping"] = map[string]any{value: value}
			})
		},
		"step input": func(b *bundle) {
			b.editProvenance(func(p map[string]any) {
				defs, _ := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")["llbDefinition"].([]any)
				asMap(defs[1])["inputs"] = []any{value + ":0"}
			})
		},
		"step input output": func(b *bundle) {
			b.editProvenance(func(p map[string]any) {
				defs, _ := child(child(child(p, "buildDefinition"), "internalParameters"), "buildConfig")["llbDefinition"].([]any)
				asMap(defs[1])["inputs"] = []any{"step0:" + value}
			})
		},
		"status": func(b *bundle) {
			b.appendStatus(frame(pbBytes(nil, 1, pbString(nil, 3, value))))
		},
	}
	for name, plant := range tests {
		t.Run(name, func(t *testing.T) {
			b := loadBundle(t, fixturePath(t, "control", "pr"))
			plant(b)
			path := filepath.Join(t.TempDir(), "planted.dockerbuild")
			b.write(t, path)
			_, err := NewBundleCollector().Collect(t.Context(), Source{Path: path})
			if !isTyped(err) {
				t.Fatalf("Collect() error = %v, want a typed error", err)
			}
			if strings.Contains(err.Error(), value) {
				t.Errorf("Collect() error %q holds the planted value", err)
			}
		})
	}
}

func TestKindStrings(t *testing.T) {
	for _, tt := range []struct{ got, want string }{
		{cacheUnknown.String(), "unknown"},
		{cacheLocal.String(), "local"},
		{cacheRegistry.String(), "registry"},
		{cacheGHA.String(), "gha"},
		{cacheS3.String(), "s3"},
		{cacheAzblob.String(), "azblob"},
		{cacheType(99).String(), "cacheType(99)"},
		{kindStep.String(), "step"},
		{kindInternal.String(), "internal"},
		{kindImport.String(), "import"},
		{kindExport.String(), "export"},
		{vertexKind(99).String(), "vertexKind(99)"},
		{provenanceRead.String(), "read"},
		{provenanceMissing.String(), "missing"},
		{provenanceUnsupported.String(), "unsupported"},
		{provenanceNoSteps.String(), "no steps"},
		{provenanceState(99).String(), "provenanceState(99)"},
	} {
		if tt.got != tt.want {
			t.Errorf("String() = %q, want %q", tt.got, tt.want)
		}
	}
}

func TestIsCredentialName(t *testing.T) {
	for _, name := range []string{
		"API_TOKEN", "apiKey", "APIKey", "GITHUBTOKEN", "Authorization", "http.header.Authorization",
		"api-key", "DB_PASSWORD", "PGPASSWORD", "AWS_SECRET_ACCESS_KEY", "AWS_ACCESS_KEY_ID", "NPM_TOKEN",
		"session_cookie", "X-Auth", "MYAPIKEY", "TOKEN2", "client.secret", "--password", "sig",
		"DB_PASS", "DOCKER_PASS", "REGISTRY_PASSWD", "MYSQL_PWD", "GPG_PASSPHRASE", "GH_PAT", "GITHUB_PAT",
		"CI_JOB_JWT", "BEARER", "AWS_CREDENTIALS", "NPM_CREDS", "API_KEYS", "KEYS", "TOKENS", "SECRETS",
		"DB_PASSWORDS", "session_cookies", "githubTokens",
		"SECRETKEY", "ACCESSKEY", "PRIVATEKEY", "SSHKEY", "AUTHKEY", "MASTERKEY", "SIGNINGKEY", "ENCRYPTIONKEY", "DBPASS", "awsSecretkey", "PGPASS", "PASSCODE", "GPG_KEY",
		"GPGPASSPHRASE", "DBPASSWD", "MYSQLPWD", "sigs", "auths", "PATS", "JWTS", "creds", "keys",
		"DB_PW", "pw", "NPM_CONFIG_OTP", "OTP_CODE", "GITHUB_OAUTH", "OAUTH2_PROXY", "SSHPASS", "KEYPASS", "STOREPASS", "PRIVKEY", "MYSTOREPASS",
	} {
		if !isCredentialName(name) {
			t.Errorf("isCredentialName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"TOKENIZERS_PARALLELISM", "AUTHOR", "KEYBOARD", "local.sharedkeyhint", "PATH", "MODE", "BUILD_ID",
		"SOURCE_DATE_EPOCH", "signature", "secretenv", "monkey", "", "_", "authors",
		"PATCH", "CREDIT", "BYPASS", "COMPASS", "passthrough", "PASSED", "keystore", "s", "S",
		"secretOpt", "git.authheadersecret", "git.authtokensecret", "http.authheadersecret",
		"git.sig.pubkey", "http.sig.pubkey", "http.sig.signature",
		"PWNED", "HOTPLUG", "LAPTOP", "OAUTHLIB", "OTP_VERSION",
	} {
		if isCredentialName(name) {
			t.Errorf("isCredentialName(%q) = true, want false", name)
		}
	}
}

// TestPublicKeyIDs checks that a step keeps the public key fingerprints that the
// official Python and PHP images set, and that nothing else passes as one.
func TestPublicKeyIDs(t *testing.T) {
	id, other := strings.Repeat("A1", 20), strings.Repeat("B2", 20)
	for _, tt := range []struct {
		entry  string
		public bool
	}{
		{"GPG_KEY=" + id, true},
		{"GPG_KEYS=" + id + " " + other, true},
		{"GPG_KEYS=" + id + "  \t" + other + " ", true},
		{"GPG_KEY=" + strings.ToLower(id), false},
		{"GPG_KEY=" + id[1:], false},
		{"GPG_KEY=" + id + "A", false},
		{"GPG_KEY=" + id[1:] + "G", false},
		{"GPG_KEYS=" + id + " abcd", false},
		{"GPG_KEYS=" + id + " ABCD " + other, false},
		{"GPG_KEYS=" + id + "," + other, false},
		{"API_KEY=" + id, false},
		{"MY_GPG_KEY=" + id, false},
		{"gpg_key=" + id, false},
		{"GPG_KEY= ", false},
	} {
		env := []any{"PATH=/bin", tt.entry, "C=d"}
		op := map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"args": []any{"make"}, "env": env}}}}
		s := mustSnapshot(t, recordWith(t, nil, op))
		step := s.Platforms[0].Steps[0]
		if step.Withheld == tt.public {
			t.Errorf("a step with %q is withheld: %v, want %v", tt.entry, step.Withheld, !tt.public)
		}
		name, _, _ := strings.Cut(tt.entry, "=")
		vars := s.Platforms[0].Environments[step.Environment]
		i := slices.IndexFunc(vars, func(e snapshot.EnvVar) bool { return e.Name == name })
		if i < 0 {
			t.Errorf("the environment has no entry for %q", tt.entry)
			continue
		}
		if vars[i].Withheld == tt.public {
			t.Errorf("%q is withheld: %v, want %v", tt.entry, vars[i].Withheld, !tt.public)
		}
	}
}

// TestPublicKeyIDThenSecret checks that a value is judged for each step,
// although the hasher keeps what it learned of a name from the step before.
func TestPublicKeyIDThenSecret(t *testing.T) {
	op := func(value string) map[string]any {
		return map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"args": []any{"make"}, "env": []any{"GPG_KEY=" + value}}}}}
	}
	id := strings.Repeat("A1", 20)
	p := mustSnapshot(t, recordWith(t, nil, op(id), op("hunter2secret"), op(id))).Platforms[0]
	for i, want := range []bool{false, true, false} {
		e := p.Environments[p.Steps[i].Environment][0]
		if p.Steps[i].Withheld != want || e.Withheld != want || e.Value.IsZero() != want {
			t.Errorf("step %d withheld = %v with %+v, want %v", i, p.Steps[i].Withheld, e, want)
		}
	}
}

// TestBuildKitOpKeys checks every key that BuildKit v0.34.0 can write in a
// step definition: the JSON names in solver/pb/ops.pb.go and json.go, and
// the attribute names in solver/pb/attr.go.
func TestBuildKitOpKeys(t *testing.T) {
	keys := []string{
		"actions", "all_proxy", "allowEmptyWildcard", "allowNotFound", "allowWildcard",
		"alwaysReplaceExistingDestPaths", "Architecture", "args", "attemptUnpackDockerCompatibility", "attrs",
		"builder", "cacheOpt", "caps", "cdiDevices", "cgroupParent", "character", "constraints", "contentCache",
		"cpuPeriod", "cpuQuota", "cpusetCpus", "cpusetMems", "cpuShares", "createDestPath", "cwd", "data", "def",
		"definition", "description", "dest", "digest", "dirCopyContents", "end", "env", "exclude_patterns",
		"export_cache", "extraHosts", "filename", "filter", "followSymlink", "ftp_proxy", "gid", "group", "Hard",
		"Host", "hostname", "http_proxy", "https_proxy", "id", "ID", "identifier", "ignore_cache",
		"include_patterns", "index", "infos", "input", "inputs", "IP", "language", "line", "linux_resources",
		"locations", "lower", "makeParents", "memory", "memorySwap", "meta", "metadata", "mode", "modeStr",
		"mounts", "mountType", "name", "Name", "network", "newpath", "no_proxy", "oldpath", "optional", "OS",
		"OSFeatures", "OSVersion", "output", "outputs", "owner", "path", "platform", "progress_group",
		"proxy_env", "ranges", "readonly", "removeMountStubsRecursive", "required_paths", "resultID",
		"secondaryInput", "secretenv", "security", "selector", "sharing", "size", "Soft", "Source",
		"sourceIndex", "src", "SSHOpt", "start", "timestamp", "TmpfsOpt", "uid", "ulimit", "upper", "user",
		"validExitCodes", "Value", "Variant", "weak",
		"Op", "exec", "source", "file", "build", "merge", "diff", "passthrough", "Action", "copy", "mkfile",
		"mkdir", "rm",
		"git.keepgitdir", "git.fullurl", "git.knownsshhosts", "git.mountsshsock", "git.checksum",
		"git.skipsubmodules", "git.mtime", "git.fetchbycommit", "git.bundle", "git.checkoutbundle",
		"git.advice", "local.session", "local.unique", "local.includepattern", "local.followpaths",
		"local.excludepatterns", "local.sharedkeyhint", "local.metadatatransfer",
		"local.metadatatransferexclude", "local.differ", "llbbuild.filename", "http.checksum", "http.filename",
		"http.perm", "http.uid", "http.gid", "image.resolvemode", "image.recordtype", "image.layerlimit",
		"image.checksum", "oci.session", "oci.store", "oci.layerlimit",
		"secretOpt", "git.authheadersecret", "git.authtokensecret", "http.authheadersecret",
		"git.sig.pubkey", "git.sig.rejectexpired", "git.sig.requiresignedtag", "git.sig.ignoresignedtag",
		"http.sig.pubkey", "http.sig.signature",
	}
	for _, k := range keys {
		if isCredentialName(k) {
			t.Errorf("isCredentialName(%q) = true for a BuildKit op key", k)
		}
	}
}

// TestRedactRulesReadTheOriginalText checks that no rule hides a value from
// another: a known value that covers part of an assignment, a URL or a proxy
// setting does not stop the rule for it, and a rule that removes part of a
// known value does not stop it being removed whole.
func TestRedactRulesReadTheOriginalText(t *testing.T) {
	text, proxy, env := scrubber.text, scrubber.proxy, scrubber.envEntry
	tests := []struct {
		name   string
		known  string
		redact func(scrubber, string, *bool) string
		in     string
		want   string
	}{
		{"known value across the = of an assignment", "N=hu", text, "RUN API_TOKEN=hunter2 make", "RUN API_TOKE*** make"},
		{"known value across the :// of a URL", "s://u", text, "ADD https://user:pass@h.example/f /", "ADD http***@h.example/f /"},
		{"known value across the ? of a URL", "f?si", text, "ADD https://h.example/f?sig=abcd /", "ADD https://h.example/***g=*** /"},
		{"known value across the @ of a proxy", "ss@p", proxy, "user:pass@proxy.example:3128", "***roxy.example:3128"},
		{"known value across a legacy ENV", "KEN a", text, "ENV API_TOKEN abcd efgh", "ENV API_TO***"},
		{"known value across the = of an environment entry", "KEN=", env, "API_TOKEN=000L", "API_TO***"},
		{"known value across the = of a proxy entry", "OXY=", env, "HTTP_PROXY=proxy.example:3128", "HTTP_PR***proxy.example:3128"},
		{"known value with a space in an assignment", "word1 word2", text, "RUN TOKEN=word1 word2 make", "RUN TOKEN=*** make"},
		{"known value with a / in the password of a URL", "pa/ss", text, "RUN curl https://alice:pa/ss@h.example/", "RUN curl https://***@h.example/"},
		{"known value with a / in the password of a proxy", "pa/ss", proxy, "alice:pa/ss@proxy.example:3128", "***@proxy.example:3128"},
		{"known value across the = of a query parameter", "00=1", proxy, "?000=1=", "?***"},
		{"known value with a # in a query", "1#xy", text, "https://h/?a=1#xy&b=c0de", "https://h/?a=***&b=***"},
		{"known values in two URLs", "pa/ss", text, "https://a:pa/ss@h https://b:pa/ss@i", "https://***@h https://***@i"},
		{"known value at both ends", "abcd", text, "abcd TOKEN=x abcd", "*** TOKEN=*** ***"},
		{"known value holding the quote that opens a value", `"abc`, text, `RUN TOKEN="abc def" make`, "RUN TOKEN=*** make"},
		{"assignment in the user information of a URL", "", text, "://TOKEN=p@ss x", "://*** x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := newScrubber(&Record{&recordData{attrs: map[string]string{"build-arg:API_TOKEN": tt.known}}})
			if err != nil {
				t.Fatalf("newScrubber() error = %v", err)
			}
			var withheld bool
			if got := tt.redact(s, tt.in, &withheld); got != tt.want || !withheld {
				t.Errorf("redact(%q) = %q, %v, want %q, true", tt.in, got, withheld, tt.want)
			}
		})
	}
}

func TestMask(t *testing.T) {
	x := strings.Repeat("abcdefgh", 17)
	tests := []struct {
		name  string
		spans [][2]int
		want  string
	}{
		{"nothing", nil, x},
		{"empty spans", [][2]int{{0, 0}, {5, 5}, {136, 136}}, x},
		{"first byte", [][2]int{{0, 1}}, "***" + x[1:]},
		{"last byte", [][2]int{{135, 136}}, x[:135] + "***"},
		{"whole string", [][2]int{{0, 136}}, "***"},
		{"across a word of bits", [][2]int{{62, 66}}, x[:62] + "***" + x[66:]},
		{"touching spans", [][2]int{{2, 4}, {4, 6}}, x[:2] + "***" + x[6:]},
		{"overlapping spans", [][2]int{{10, 20}, {2, 12}}, x[:2] + "***" + x[20:]},
		{"separate spans", [][2]int{{1, 2}, {3, 4}}, x[:1] + "***" + x[2:3] + "***" + x[4:]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mask{n: len(x)}
			for _, s := range tt.spans {
				m.mark(s[0], s[1])
			}
			if got := m.apply(x); got != tt.want {
				t.Errorf("apply() = %q, want %q", got, tt.want)
			}
		})
	}
	var empty mask
	if got := empty.apply(""); got != "" {
		t.Errorf("apply() of an empty string = %q", got)
	}
	unmarked := mask{n: 10}
	if got := unmarked.next(3, true); got != 10 {
		t.Errorf("next(3, true) of an unmarked mask = %d, want 10", got)
	}
	if got := unmarked.next(3, false); got != 3 {
		t.Errorf("next(3, false) of an unmarked mask = %d, want 3", got)
	}
	full := mask{n: 70}
	full.mark(0, 70)
	if got := full.next(0, false); got != 70 {
		t.Errorf("next(0, false) of a full mask = %d, want 70", got)
	}
}

// TestRedactTimeIsLinear checks that a string takes time in proportion to
// its length, in the shapes that cost most: many known values, with a rule
// mark after all of them or across all of them.
func TestRedactTimeIsLinear(t *testing.T) {
	s, err := newScrubber(&Record{&recordData{attrs: map[string]string{"build-arg:API_TOKEN": "abcd"}}})
	if err != nil {
		t.Fatalf("newScrubber() error = %v", err)
	}
	fastest := func(x string) time.Duration {
		best := time.Duration(math.MaxInt64)
		for range 5 {
			start := time.Now()
			var withheld bool
			s.text(x, &withheld)
			best = min(best, time.Since(start))
		}
		return best
	}
	for _, tt := range []struct {
		name string
		text func(n int) string
	}{
		{"rule mark after the known values", func(n int) string { return strings.Repeat("abcdX", n/5) + " TOKEN=y" }},
		{"rule mark across the known values", func(n int) string { return "TOKEN=" + strings.Repeat("abcdX", n/5) }},
		{"URLs whose port is not a number, with no @", func(n int) string { return strings.Repeat("a://x:y/", n/8) }},
		{"URLs that start with a scheme, with no @", func(n int) string { return strings.Repeat("a://", n/4) }},
		{"labels that are not credentials", func(n int) string { return strings.Repeat("ab: ", n/4) }},
		{"one long name before many labels", func(n int) string { return strings.Repeat("a", n/2) + strings.Repeat(" :", n/4) }},
		{"options that are not credentials", func(n int) string { return strings.Repeat(" -a b", n/5) }},
		{"attached options inside one another's quotes", func(n int) string { return strings.Repeat(` -ux'\''`, n/8) }},
		{"options inside one another's quotes", func(n int) string { return strings.Repeat(` -u \'"'`, n/8) }},
		{"options inside one another's continuations", func(n int) string { return strings.Repeat("-U=?\\\n", n/6) }},
		{"attached options after quotes", func(n int) string { return strings.Repeat(`\"-ux`, n/6) }},
		{"listed options with no colon", func(n int) string { return strings.Repeat(`'-u',"x`, n/7) }},
		{"quoted options inside one another's words", func(n int) string { return strings.Repeat(`"--token" '`, n/11) }},
		{"quoted options inside escaped quotes", func(n int) string { return strings.Repeat(`"--token",\"`, n/12) }},
		{"values inside one another", func(n int) string { return strings.Repeat(` --token \`, n/10) }},
		{"passwords inside one another", func(n int) string { return strings.Repeat(` -u 'a:"`, n/8) }},
		{"users with escaped colons", func(n int) string { return strings.Repeat(`-ux\:\ `, n/7) }},
		{"users with escaped colons before a password", func(n int) string { return strings.Repeat(`-ux\:\ `, n/7) + ":p" }},
		{"quoted users with escaped colons", func(n int) string { return strings.Repeat(`-u"\:\ `, n/7) + `:p` }},
		{"users before a password in quotes", func(n int) string { return strings.Repeat(`-u"\ `, n/10) + ":" + strings.Repeat("p", n/2) + `"` }},
		{"values joined to quoted options", func(n int) string { return strings.Repeat(`"-u"x\:\ `, n/9) }},
		{"listed options in continued strings", func(n int) string { return strings.Repeat("'-u',\\\n\"x", n/9) }},
		{"labels in escaped quotes", func(n int) string { return strings.Repeat(`\"key\":\"`, n/10) }},
		{"labels in escaped quotes that do not close", func(n int) string { return strings.Repeat(`\"key\":\\\"`, n/12) }},
		{"labels with long runs of backslashes", func(n int) string { return strings.Repeat(strings.Repeat(`\`, 1000)+`"key":`, n/1006) }},
		{"labels inside one another's lines", func(n int) string { return strings.Repeat("key: ", n/5) }},
		{"wrapped labels inside one another's lines", func(n int) string { return strings.Repeat("[key]: ", n/7) }},
		{"wrapped labels inside one another's words", func(n int) string { return strings.Repeat(`[key]=\"\"`, n/10) }},
		{"arrows", func(n int) string { return strings.Repeat(`key => `, n/7) }},
		{"arrows with nothing between", func(n int) string { return strings.Repeat(`key=>'`, n/6) }},
		{"names in brackets", func(n int) string { return strings.Repeat(`["key"]="`, n/9) }},
		{"spaces before labels", func(n int) string { return strings.Repeat(strings.Repeat(" ", 1000)+"=", n/1001) }},
		{"combined options", func(n int) string { return strings.Repeat(` -su '`, n/6) }},
		{"options joined to users", func(n int) string { return strings.Repeat(` --user='`, n/9) }},
		{"date formats", func(n int) string { return strings.Repeat(`date -u '+%H `, n/13) }},
		{"public keys inside one another", func(n int) string { return strings.Repeat("GPG_KEY=", n/8) }},
		{"public keys inside one another's quotes", func(n int) string { return strings.Repeat(`GPG_KEYS="`, n/10) }},
		{"key IDs in quotes", func(n int) string { return strings.Repeat(` --recv-keys "$A`, n/16) }},
		{"user and group IDs", func(n int) string { return strings.Repeat(`$(id -u):$(id -g)"'`, n/19) }},
		{"quoted commands", func(n int) string { return strings.Repeat(`"$(id -u):$(id -g)" `, n/20) }},
		{"options before a colon in other quotes", func(n int) string { return strings.Repeat(`'-u"`, n/4) }},
		{"spaces before options", func(n int) string { return strings.Repeat(strings.Repeat(" ", 1000)+"-u", n/1002) }},
		{"continued words", func(n int) string { return strings.Repeat("--key=`\n", n/8) }},
		{"a user:password whose quote does not close", func(n int) string { return "curl -u\"" + strings.Repeat("a:", n/2) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			small, large := tt.text(maxStringBytes/16-64), tt.text(maxStringBytes-64)
			if ratio := float64(fastest(large)) / float64(fastest(small)); ratio > 64 {
				t.Errorf("text() of 16 times the length took %.1f times as long, want about 16", ratio)
			}
		})
	}
}

// TestWordReader checks every string of up to 6 of the bytes that matter, from
// every start: both ways to find the end of a word agree with valueEnd.
func TestWordReader(t *testing.T) {
	texts := []string{""}
	for i := 0; len(texts[i]) < 6; i++ {
		for _, c := range []string{" ", "'", `"`, `\`, ":", "x"} {
			texts = append(texts, texts[i]+c)
		}
	}
	for i := 0; len(texts[i]) < 4; i++ {
		for _, c := range []string{"\\\n", "\\\r\n", "`\n", "`\r\n", "`", "\r", `"`, ":", "x"} {
			texts = append(texts, texts[i]+c)
		}
	}
	for _, s := range texts {
		for _, w := range []wordReader{{s: s, colon: -1}, {s: s, colon: -1, ends: wordEnds(s)}} {
			for i := range len(s) {
				want := valueEnd(s, i)
				if end, hasColon := w.word(i); end != want || hasColon != strings.Contains(s[i:want], ":") {
					t.Fatalf("word(%d) of %q = %d, %v, want %d and whether that word has a colon", i, s, end, hasColon, want)
				}
				if got, all := (&wordReader{s: s}).userEnd(i), userEnds(s)[i]; got != all {
					t.Fatalf("userEnd(%d) of %q = %v, but userEnds() has %v", i, s, got, all)
				}
			}
		}
	}
}

// naiveScrub is the reference for scrubber.scrub. It marks every byte that
// an occurrence of a known value covers; when there is one, the bytes of x
// behind those that the rules mark in x with the known values replaced; the
// bytes that the rules mark in x; and then, while that marks more, at most
// maxRereads times, the bytes behind those that the rules mark in x with
// every marked byte replaced. If the last reading still marked more, it
// withholds x whole.
func naiveScrub(known []string, x string, r ruleSet) (string, bool) {
	covered := naiveCover(known, x)
	for i := 0; i+fragmentBytes <= len(x); i++ {
		for _, v := range known {
			if len(v) >= fragmentBytes && strings.Contains(v, x[i:i+fragmentBytes]) {
				start, end := i, i+fragmentBytes
				for k := 1; k < utf8.UTFMax && start > 0 && !utf8.RuneStart(x[start]); k++ {
					start--
				}
				for k := 1; k < utf8.UTFMax && end < len(x) && !utf8.RuneStart(x[end]); k++ {
					end++
				}
				for j := start; j < end; j++ {
					covered[j] = true
				}
			}
		}
	}
	hasKnown := slices.Contains(covered, true)
	if hasKnown {
		naiveReread(x, covered, r)
	}
	mx := mask{n: len(x)}
	hit := r.mark(x, &mx) || hasKnown
	for i := range len(x) {
		covered[i] = covered[i] || mx.next(i, true) == i
	}
	settled := !slices.Contains(covered, true)
	for n := 0; !settled && n < maxRereads; n++ {
		settled = !naiveReread(x, covered, r)
	}
	if !settled {
		return withheldValue, true
	}
	return naiveApply(x, covered), hit
}

// naiveReread marks the bytes of x behind those that the rules mark in x
// with each run of covered bytes replaced, and reports whether it marked
// any that were not covered.
func naiveReread(x string, covered []bool, r ruleSet) bool {
	var y []byte
	// origin holds the bytes of x behind each byte of y.
	var origin [][2]int
	for i := 0; i < len(x); {
		j := i + 1
		if !covered[i] {
			y = append(y, x[i])
			origin = append(origin, [2]int{i, j})
			i = j
			continue
		}
		for j < len(x) && covered[j] {
			j++
		}
		for k := range len(withheldValue) {
			y = append(y, withheldValue[k])
			origin = append(origin, [2]int{i, j})
		}
		i = j
	}
	my := mask{n: len(y)}
	r.mark(string(y), &my)
	added := false
	for k, o := range origin {
		if my.next(k, true) == k {
			for i := o[0]; i < o[1]; i++ {
				added = added || !covered[i]
				covered[i] = true
			}
		}
	}
	return added
}

func FuzzScrub(f *testing.F) {
	f.Add("N=hu", "", "RUN API_TOKEN=hunter2 make", uint8(textRules))
	f.Add("s://u", "", "ADD https://user:pass@h.example/f /", uint8(stringRules))
	f.Add("ss@p", "pass", "user:pass@proxy.example:3128", uint8(proxyRules))
	f.Add("KEN=", "", "API_TOKEN=000L", uint8(envRules))
	f.Add("pa/ss", "", "https://a:pa/ss@h https://b:pa/ss@i", uint8(textRules))
	f.Add("1#xy", "#xy&", "https://h/?a=1#xy&b=c0de", uint8(stringRules))
	f.Add("1#xy", "", "://?00&1#xy", uint8(stringRules))
	f.Add("00=1", "", "?000=1=", uint8(proxyRules))
	f.Add("00??", "", "00??&@", uint8(proxyRules))
	f.Add("", "", "?TOKEN:=", uint8(proxyRules))
	f.Add("0000", "", "0://0://0://0@0", uint8(textRules))
	f.Add("abcd", "cdef", "ENV API_TOKEN abcdef ghij", uint8(textRules))
	f.Add(`ab"cd`, "", `TOKEN="ab"cd correct horse battery"`, uint8(stringRules))
	f.Add(`zzab"cdefg`, "", `TOKEN="ab"cdefg correct horse battery"`, uint8(stringRules))
	f.Add("p@ss", "", "HTTPS_PROXY=http://proxy.example:3128/?user=p@ss&Expires=1730000000&Signature=abcdef0123", uint8(envRules))
	f.Add("zzp@ssw0rd9", "", "HTTPS_PROXY=http://proxy.example:3128/?user=p@ssw0rd9&Signature=abcdef0123", uint8(envRules))
	f.Fuzz(func(t *testing.T, k1, k2, x string, kind uint8) {
		r := ruleSet(kind % 4)
		s, err := newScrubber(&Record{&recordData{attrs: map[string]string{"build-arg:API_TOKEN": k1, "build-arg:OTHER_TOKEN": k2}}})
		if err != nil || len(x) > maxStringBytes {
			return
		}
		var known []string
		for _, v := range []string{k1, k2} {
			if scrubbable(v) {
				known = append(known, v)
			}
		}
		var withheld bool
		got := s.scrub(x, &withheld, r)
		if want, hit := naiveScrub(known, x, r); got != want || withheld != hit {
			t.Fatalf("scrub(%q) with %q = %q, %v, want %q, %v", x, known, got, withheld, want, hit)
		}
		if utf8.ValidString(x) && !utf8.ValidString(got) {
			t.Fatalf("scrub(%q) with %q = %q, which is not valid UTF-8", x, known, got)
		}
		if strings.Contains(k1+k2, "*") {
			return
		}
		for _, v := range known {
			if strings.Contains(got, v) {
				t.Fatalf("scrub(%q) = %q, which holds the known value %q", x, got, v)
			}
			for i := 0; i+fragmentBytes <= len(v); i++ {
				if strings.Contains(got, v[i:i+fragmentBytes]) {
					t.Fatalf("scrub(%q) = %q, which holds %q of the known value %q", x, got, v[i:i+fragmentBytes], v)
				}
			}
		}
		if twice := s.scrub(got, &withheld, r); twice != got {
			t.Fatalf("scrub(%q) with %q = %q, then %q", x, known, got, twice)
		}
	})
}

// redactWith applies one rule to s.
func redactWith(rule func(string, *mask) bool, s string) (string, bool) {
	m := mask{n: len(s)}
	hit := rule(s, &m)
	return m.apply(s), hit
}

func TestRedactURLs(t *testing.T) {
	image := "docker-image://docker.io/library/alpine:3.22@sha256:" + hex64('a')
	tests := []struct {
		in      string
		want    string
		matched bool
	}{
		{"https://user:pass@example.com/path", "https://***@example.com/path", true},
		{"https://user:p@ss@example.com/", "https://***@example.com/", true},
		{"https://example.com/file?a=1&b=two&c", "https://example.com/file?a=***&b=***&***", true},
		{"https://example.com/file?a=1#frag?x=y", "https://example.com/file?a=***#frag?x=y", true},
		{"https://example.com/repo.git#main:sub", "https://example.com/repo.git#main:sub", false},
		{"HTTPS://USER:PASS@EXAMPLE.COM/", "HTTPS://***@EXAMPLE.COM/", true},
		{"http://user:pass@[::1]:8080/x?k=v", "http://***@[::1]:8080/x?k=***", true},
		{"http://[::1]:8080/x", "http://[::1]:8080/x", false},
		{image, image, false},
		{"docker-image://alpine@sha256:" + hex64('b'), "docker-image://alpine@sha256:" + hex64('b'), false},
		{"oci-layout://store@sha256:" + hex64('c'), "oci-layout://store@sha256:" + hex64('c'), false},
		{"curl -u x https://u:p@a.example/f -o out", "curl -u x https://***@a.example/f -o out", true},
		{`"https://u:p@a.example"`, `"https://***@a.example"`, true},
		{"https://a.example/?u=https://u:p@b.example/?t=1", "https://a.example/?u=https://***@b.example/?t=***", true},
		{"https://proxy.example/https://u:p@b.example/", "https://proxy.example/https://***@b.example/", true},
		{"https://a.example/#https://u:p@b.example/", "https://a.example/#https://***@b.example/", true},
		{"://u:p@host", "://***@host", true},
		{"https://@host/", "https://@host/", false},
		{"local://context", "local://context", false},
		{"https://\xc3\xbc:p\xc3\xa4ss@b\xc3\xbccher.example/f", "https://***@b\xc3\xbccher.example/f", true},
		{"https://example.com/?q=\xc3\xbc#\xc3\xa9", "https://example.com/?q=***#\xc3\xa9", true},
		{"no url here", "no url here", false},
		{"https://example.com/?", "https://example.com/?", false},
		{"https://example.com/?a=&&b", "https://example.com/?a=&&***", true},
		{"https://alice:pa/ss@h.example/f", "https://***@h.example/f", true},
		{"https://alice:pa?ss@h.example/f", "https://***@h.example/f", true},
		{"https://alice:pa#ss@h.example/f", "https://***@h.example/f", true},
		{"https://alice:/ss@h.example/f", "https://***@h.example/f", true},
		{"https://alice:pa/s?s#s@h.example/f?k=v", "https://***@h.example/f?k=***", true},
		{"http://[::1]:pa/ss@h.example/", "http://***@h.example/", true},
		{"https://alice://ss@h.example/f", "https://***@h.example/f", true},
		{"https://alice:pa'ss@h.example/f", "https://***@h.example/f", true},
		{`https://alice:pa"ss@h.example/f`, "https://***@h.example/f", true},
		{"https://alice:pa<ss>@h.example/f", "https://***@h.example/f", true},
		{"https://alice:p@ss/word@h.example/f", "https://***@h.example/f", true},
		{"https://alice:p@ss?word@h.example/f", "https://***@h.example/f", true},
		{"https://alice:p@ss#word@h.example/f", "https://***@h.example/f", true},
		{"git+https://alice:tok@github.com/org/repo.git@v1", "git+https://***@v1", true},
		{"git+ssh://git@github.com/org/repo.git@v1.2.3", "git+ssh://***@github.com/org/repo.git@v1.2.3", true},
		{"https://http://u:p@b.example/?t=1", "https://***@b.example/?t=***", true},
		{"https://http://b.example/?t=1", "https://http://b.example/?t=***", true},
		{"https://cdn.jsdelivr.net/npm/react@18.3.1/index.js", "https://cdn.jsdelivr.net/npm/react@18.3.1/index.js", false},
		{"http://localhost:4873/@types/node", "http://***@types/node", true},
		{"http://[::1]:8080/@x", "http://***@x", true},
		{"http://[::1]/@x", "http://[::1]/@x", false},
		{"http://10.0.0.5/x@y", "http://10.0.0.5/x@y", false},
		{"https://www.mail-archive.com/users@tomcat.apache.org/m.html", "https://www.mail-archive.com/users@tomcat.apache.org/m.html", false},
		{"git+https://github.com/org/repo.git@v1.2", "git+https://github.com/org/repo.git@v1.2", false},
		{"https://user:1234/x@h.example/f", "https://***@h.example/f", true},
		{"https://first.last:1234/x@h.example/f", "https://***@h.example/f", true},
		{"https://john@example.com:se/cret@git.example/repo", "https://***@git.example/repo", true},
		{"https://john@example.com:se?cret@git.example/repo", "https://***@git.example/repo", true},
		{"https://john@example.com:1234/x@git.example/repo", "https://***@git.example/repo", true},
		{"git+ssh://git@gitlab.corp.example:2222/org/repo.git@v1", "git+ssh://***@v1", true},
		{"git+https://git.corp.example:8443/org/repo.git@v1", "git+https://***@v1", true},
		{"https://user:ab:12/x@h.example/f", "https://***@h.example/f", true},
		{"https://tok/en@h.example/f", "https://***@h.example/f", true},
		{"https://to+k.en/x@h.example/f", "https://***@h.example/f", true},
		{"http://localhost/x@y", "http://***@y", true},
		{"file:///app/@types/x", "file:///app/@types/x", false},
		{"http://[::1/ss@h.example/", "http://***@h.example/", true},
		{"http://[::1]pa/ss@h.example/", "http://***@h.example/", true},
		{"http://host:port/path", "http://host:port/path", false},
		{"https://a.example:pa/x https://b.example/@y", "https://a.example:pa/x https://b.example/@y", false},
	}
	for _, tt := range tests {
		got, matched := redactWith(markURLs, tt.in)
		if got != tt.want || matched != tt.matched {
			t.Errorf("markURLs(%q) = %q, %v, want %q, %v", tt.in, got, matched, tt.want, tt.matched)
		}
		if again, _ := redactWith(markURLs, got); again != got {
			t.Errorf("markURLs(%q) = %q, want it unchanged", got, again)
		}
	}
}

func TestRedactText(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		matched bool
	}{
		{"ENV API_TOKEN=abcd", "ENV API_TOKEN=***", true},
		{"ENV \xc3\xa9API_TOKEN=abcd", "ENV \xc3\xa9API_TOKEN=***", true},
		{"ENV API_TOKEN=\"caf\xc3\xa9 \xe2\x80\x9cx\xe2\x80\x9d\" C=d", "ENV API_TOKEN=*** C=d", true},
		{"ENV API_TOKEN=\xff\xfe\xfd C=d", "ENV API_TOKEN=*** C=d", true},
		{"ENV A=b API_TOKEN=abcd C=d", "ENV A=b API_TOKEN=*** C=d", true},
		{"ENV A=b \\\n    API_TOKEN=abcd \\\n    C=d", "ENV A=b \\\n    API_TOKEN=*** \\\n    C=d", true},
		{`ENV API_TOKEN="a b c" C=d`, "ENV API_TOKEN=*** C=d", true},
		{`ENV API_TOKEN='a b' C=d`, "ENV API_TOKEN=*** C=d", true},
		{`ENV API_TOKEN="a \" b" C=d`, "ENV API_TOKEN=*** C=d", true},
		{`ENV API_TOKEN="unterminated C=d`, "ENV API_TOKEN=***", true},
		{`ENV API_TOKEN=a\ b C=d`, "ENV API_TOKEN=*** C=d", true},
		{"ENV API_TOKEN=a=b=c", "ENV API_TOKEN=***", true},
		{"ENV API_TOKEN= C=d", "ENV API_TOKEN= C=d", true},
		{"ENV API_TOKEN abcd efgh", "ENV API_TOKEN ***", true},
		{"env api_token abcd", "env api_token ***", true},
		{"ENV API_TOKEN \\\n    abcd", "ENV API_TOKEN \\\n    ***", true},
		{"ENV \\\r\n API_TOKEN \\\r\n    abcd", "ENV \\\r\n API_TOKEN \\\r\n    ***", true},
		{"ENV\\\nAPI_TOKEN abcd", "ENV\\\nAPI_TOKEN ***", true},
		{"ONBUILD ENV API_TOKEN abcd", "ONBUILD ENV API_TOKEN ***", true},
		{"ENV MODE abcd", "ENV MODE abcd", false},
		{"ENV API_TOKEN", "ENV API_TOKEN", true},
		{"ARG API_TOKEN", "ARG API_TOKEN", false},
		{"ARG API_TOKEN=abcd", "ARG API_TOKEN=***", true},
		{"RUN <<EOF\nexport API_TOKEN=abcd\necho hi\nEOF", "RUN <<EOF\nexport API_TOKEN=***\necho hi\nEOF", true},
		{"RUN curl --password=abcd https://x", "RUN curl --password=*** https://x", true},
		{`RUN curl -H "Authorization: Bearer abcd" https://x`, `RUN curl -H "Authorization: ***" https://x`, true},
		{`RUN curl --header 'PRIVATE-TOKEN: abcd' https://x`, `RUN curl --header 'PRIVATE-TOKEN: ***' https://x`, true},
		{"RUN curl -H Authorization:abcd https://x", "RUN curl -H Authorization:*** https://x", true},
		{"password: abcd\nuser: app", "password: ***\nuser: app", true},
		{"  - token:   abcd efgh\n", "  - token:   ***\n", true},
		{"[pypi]\npassword = abcd\nusername = u", "[pypi]\npassword = ***\nusername = u", true},
		{`{"password": "ab cd", "user": "u"}`, `{"password": "***", "user": "u"}`, true},
		{`password: ""`, `password: ""`, true},
		{`RUN echo password": abcd`, `RUN echo password": ***`, true},
		{"RUN docker login -u ci --password abcd registry.example", "RUN docker login -u ci --password *** registry.example", true},
		{"RUN tool --api-key \"ab cd\" --verbose", "RUN tool --api-key *** --verbose", true},
		{"RUN tool --password --verbose", "RUN tool --password --verbose", false},
		{"RUN curl -u ci:abcd https://x", "RUN curl -u ci:*** https://x", true},
		{"RUN curl --user ci:abcd https://x", "RUN curl --user ci:*** https://x", true},
		{"RUN curl -U ci:abcd https://x", "RUN curl -U ci:*** https://x", true},
		{"RUN curl --proxy-user ci:abcd https://x", "RUN curl --proxy-user ci:*** https://x", true},
		{"RUN curl -uci:abcd https://x", "RUN curl -uci:*** https://x", true},
		{"RUN curl -Ua@b.example:abcd https://x", "RUN curl -Ua@b.example:*** https://x", true},
		{`RUN curl -u "ci:abcd" https://x`, `RUN curl -u "ci:***" https://x`, true},
		{`RUN curl -u'ci:ab cd' https://x`, `RUN curl -u'ci:***' https://x`, true},
		{`RUN curl -u "ci:ab"cd https://x`, `RUN curl -u "ci:***"*** https://x`, true},
		{`RUN curl -u "ci":abcd https://x`, `RUN curl -u "ci":*** https://x`, true},
		{`RUN curl -u "ci:a\"b" https://x`, `RUN curl -u "ci:***" https://x`, true},
		{`RUN curl -u ci\:x:ab https://x`, `RUN curl -u ci\:x:*** https://x`, true},
		{`RUN ["mysql", "--password", "ab cd", "db"]`, `RUN ["mysql", "--password", "***", "db"]`, true},
		{`RUN ["mysql","--password","a\"b","db"]`, `RUN ["mysql","--password","***","db"]`, true},
		{"RUN [\"mysql\", \"--password\", \\\n  \"abcd\"]", "RUN [\"mysql\", \"--password\", \\\n  \"***\"]", true},
		{`RUN ["mysql", "--password", "abcd`, `RUN ["mysql", "--password", "***`, true},
		{`RUN ["curl", "-u", "ci:abcd", "https://x"]`, `RUN ["curl", "-u", "ci:***", "https://x"]`, true},
		{`RUN ["curl", "-u", "ci:abcd`, `RUN ["curl", "-u", "***`, true},
		{`RUN python -c "run(['curl', '-u', 'ci:abcd'])"`, `RUN python -c "run(['curl', '-u', 'ci:***'])"`, true},
		{`RUN ["curl", "-uci:abcd", "https://x"]`, `RUN ["curl", "-uci:***`, true},
		{`RUN sh -c "--password abcd"`, `RUN sh -c "--password ***`, true},
		{`RUN mysql "--password" SEKRET12 db`, `RUN mysql "--password" *** db`, true},
		{`RUN mysql '--password' "SEK RET12" db`, `RUN mysql '--password' *** db`, true},
		{"RUN mysql '--password' \\\n  SEKRET12", "RUN mysql '--password' \\\n  ***", true},
		{`RUN mysql "--password"=SEKRET12 db`, `RUN mysql "--password"=*** db`, true},
		{`RUN mysql "--password"="SEK RET12" db`, `RUN mysql "--password"=*** db`, true},
		{`RUN curl "--user"="ci:SEKRET12" https://x`, `RUN curl "--user"="ci:***" https://x`, true},
		{`RUN curl "-u"ci:SEKRET12 https://x`, `RUN curl "-u"ci:*** https://x`, true},
		{`RUN curl "-u""ci:SEKRET12" https://x`, `RUN curl "-u""ci:***" https://x`, true},
		{`RUN x "--password"= db`, `RUN x "--password"= db`, false},
		{`CMD ["python", "-u"]`, `CMD ["python", "-u"]`, false},
		{`RUN curl "-u" ci:SEKRET12 https://x`, `RUN curl "-u" ci:*** https://x`, true},
		{`RUN curl "--user" "ci:SEKRET12" https://x`, `RUN curl "--user" "ci:***" https://x`, true},
		{`RUN sh -c "run([\"mysql\", \"--password\", \"SEKRET12\"])"`, `RUN sh -c "run([\"mysql\", \"--password\", \"***\"])"`, true},
		{`RUN sh -c "mysql \"--password\" \"SEKRET12\" db"`, `RUN sh -c "mysql \"--password\" \"***\" db"`, true},
		{`RUN sh -c "curl \"-u\" \"ci:SEKRET12\" x"`, `RUN sh -c "curl \"-u\" \"ci:***\" x"`, true},
		{`RUN sh -c "f([\"--password\", \"a\\\"SEKRET12\"])"`, `RUN sh -c "f([\"--password\", \"***\"])"`, true},
		{`x "` + strings.Repeat(`\`, 15) + `"--password", ` + strings.Repeat(`\`, 15) + `"SEKRET12 y`, `x "` + strings.Repeat(`\`, 15) + `"--password", ` + strings.Repeat(`\`, 15) + `"***`, true},
		{`RUN python -c "f(['--password', 'ab\'SEKRET12'])"`, `RUN python -c "f(['--password', '***'])"`, true},
		{`RUN python -c "f(['--password', b'SEKRET12'])"`, `RUN python -c "f(['--password', b'***'])"`, true},
		{`RUN python -c "f(['--password', pw])"`, `RUN python -c "f(['--password', pw])"`, false},
		{`RUN ["mysql", "--password", ""]`, `RUN ["mysql", "--password", ""]`, false},
		{`RUN x "--password \ --token SEKRET12`, `RUN x "--password *** ***`, true},
		{`RUN x --password "--token" SEKRET12`, `RUN x --password *** ***`, true},
		{`RUN x "--password"; make`, `RUN x "--password"; make`, false},
		{"ENV GPG_KEY " + strings.Repeat("A1", 20), "ENV GPG_KEY " + strings.Repeat("A1", 20), false},
		{"ENV GPG_KEY abcd", "ENV GPG_KEY ***", true},
		{`RUN ["tool", "--password", "--verbose"]`, `RUN ["tool", "--password", "--verbose"]`, false},
		{`CMD ["python", "-u", "app.py", "http://h.example:80"]`, `CMD ["python", "-u", "app.py", "http://h.example:80"]`, false},
		{`CMD ["run", "-u1000", "a:b"]`, `CMD ["run", "-u1000", "a:b"]`, false},
		{`RUN echo "--password" && echo "x"`, `RUN echo "--password" && echo "x"`, false},
		{"ENV GPG_KEY=" + strings.Repeat("A1", 20) + " B=c", "ENV GPG_KEY=" + strings.Repeat("A1", 20) + " B=c", false},
		{"ENV GPG_KEY=abcd", "ENV GPG_KEY=***", true},
		{"RUN pip install -U requests && curl -uroot https://x", "RUN pip install -U requests && curl -uroot https://x", false},
		{"RUN useradd -u 1000 app && pip install --user requests", "RUN useradd -u 1000 app && pip install --user requests", false},
		{"RUN echo user: app && mkdir -p /a && docker run -p 8080:80 x", "RUN echo user: app && mkdir -p /a && docker run -p 8080:80 x", false},
		{"LABEL url=https://h.example:8443/x", "LABEL url=https://h.example:8443/x", false},
		{"RUN git clone https://x-access-token:abcd@github.com/o/r.git", "RUN git clone https://***@github.com/o/r.git", true},
		{"RUN X=TOKEN=abcd make", "RUN X=TOKEN=*** make", true},
		{"ADD https://u:p@example.com/f.tgz /", "ADD https://***@example.com/f.tgz /", true},
		{"FROM alpine:3.22@sha256:" + hex64('a'), "FROM alpine:3.22@sha256:" + hex64('a'), false},
		{"RUN echo $TOKEN", "RUN echo $TOKEN", false},
		{"COPY --chown=app:app . .", "COPY --chown=app:app . .", false},
		{`RUN curl -d "{\"password\":\"ab cd\"}" https://x`, `RUN curl -d "{\"password\":\"***\"}" https://x`, true},
		{`RUN curl -d "{\"password\": \"ab cd\", \"user\": \"u\"}"`, `RUN curl -d "{\"password\": \"***\", \"user\": \"u\"}"`, true},
		{`RUN curl -d "{\"password\":\"ab cd`, `RUN curl -d "{\"password\":\"***`, true},
		{`RUN sh -c "curl -d \"{\\\"password\\\":\\\"ab cd\\\"}\" x"`, `RUN sh -c "curl -d \"{\\\"password\\\":\\\"***\\\"}\" x"`, true},
		{`RUN x "{\"a\":\"{\\\"password\\\":\\\"a\\\\\\\"b\\\"}\"}"`, `RUN x "{\"a\":\"{\\\"password\\\":\\\"***\\\"}\"}"`, true},
		{`RUN x "{\"password\":\"\"}"`, `RUN x "{\"password\":\"\"}"`, true},
		{`RUN x "{\"password\": 1234}"`, `RUN x "{\"password\": ***`, true},
		{`RUN node -e "f({password:\"ab cd\"})"`, `RUN node -e "f({password:***`, true},
		{`RUN sh -c "API_TOKEN=\"ab cd\" make"`, `RUN sh -c "API_TOKEN=*** make"`, true},
		{`RUN sh -c "API_TOKEN=\"ab cd\"ef make"`, `RUN sh -c "API_TOKEN=*** make"`, true},
		{`RUN x "{\"user\":\"ab cd\"}"`, `RUN x "{\"user\":\"ab cd\"}"`, false},
		{`RUN php -r "f(['password' => 'ab cd', 'user' => 'u']);"`, `RUN php -r "f(['password' => '***', 'user' => 'u']);"`, true},
		{`RUN x "password" => "ab cd"`, `RUN x "password" => "***"`, true},
		{`RUN x \"password\" => \"ab cd\"`, `RUN x \"password\" => \"***\"`, true},
		{`:password => abcd`, `:password => ***`, true},
		{`:password=> 'ab cd'`, `:password=*** '***'`, true},
		{`'password'=>'ab cd'`, `'password'=>***`, true},
		{`password=>'ab cd'`, `password=***`, true},
		{"RUN php -r \"password => ab\ncd\"", "RUN php -r \"password =>***", true},
		{"pw:password: ab cd\nx", "pw:*** ***\nx", true},
		{`DB_PW="a API_TOKEN='b" cd'`, "DB_PW=***", true},
		{`'user' => 'ab cd'`, `'user' => 'ab cd'`, false},
		{`RUN python -c 'os.environ["API_TOKEN"] = "ab cd"'`, `RUN python -c 'os.environ["API_TOKEN"] = "***"'`, true},
		{`os.environ['API_TOKEN']="ab cd"; f()`, `os.environ['API_TOKEN']=*** f()`, true},
		{`sh -c "os.environ[\"API_TOKEN\"] = \"ab cd\""`, `sh -c "os.environ[\"API_TOKEN\"] = \"***\""`, true},
		{"RUN curl -d user[password]=abcd https://x", "RUN curl -d user[password]=*** https://x", true},
		{`ENV "API_TOKEN"="ab cd" C=d`, `ENV "API_TOKEN"=*** C=d`, true},
		{`ENV 'API_TOKEN'="ab"cd C=d`, `ENV 'API_TOKEN'=*** C=d`, true},
		{`"API_TOKEN"= "ab cd"`, `"API_TOKEN"= "***"`, true},
		{`ENV "MODE"="x"`, `ENV "MODE"="x"`, false},
		{`os.environ["MODE"] = "x"`, `os.environ["MODE"] = "x"`, false},
		{"RUN tool --password `\n  abcd", "RUN tool --password `\n  ***", true},
		{"RUN tool --password `\r\n  abcd", "RUN tool --password `\r\n  ***", true},
		{"ENV API_TOKEN `\n  abcd", "ENV API_TOKEN `\n  ***", true},
		{"ENV `\r\n API_TOKEN `\r\n  abcd", "ENV `\r\n API_TOKEN `\r\n  ***", true},
		{"ENV API_TOKEN=ab`\ncd C=d", "ENV API_TOKEN=*** C=d", true},
		{"ENV API_TOKEN=ab\\\r\ncd C=d", "ENV API_TOKEN=*** C=d", true},
		{"RUN [\"mysql\", \"--password\", `\n  \"abcd\"]", "RUN [\"mysql\", \"--password\", `\n  \"***\"]", true},
		{"RUN curl -fsSLu ci:abcd https://x", "RUN curl -fsSLu ci:*** https://x", true},
		{`RUN curl -su "ci:ab cd" https://x`, `RUN curl -su "ci:***" https://x`, true},
		{"RUN curl -4sU ci:abcd https://x", "RUN curl -4sU ci:*** https://x", true},
		{`RUN ["curl", "-fsSLu", "ci:abcd", "https://x"]`, `RUN ["curl", "-fsSLu", "ci:***", "https://x"]`, true},
		{`RUN sh -c "curl -su \"ci:abcd\" x"`, `RUN sh -c "curl -su \"ci:*** x"`, true},
		{"RUN curl --user=ci:abcd https://x", "RUN curl --user=ci:*** https://x", true},
		{`RUN curl --proxy-user="ci:ab cd" https://x`, `RUN curl --proxy-user="ci:***" https://x`, true},
		{`RUN ["curl", "--user=ci:abcd"]`, `RUN ["curl", "--user=ci:***`, true},
		{`CMD ["tool", "--user=ci", "a:b"]`, `CMD ["tool", "--user=ci", "a:b"]`, false},
		{"RUN ./configure --user=nginx --group=nginx", "RUN ./configure --user=nginx --group=nginx", false},
		{"RUN set -eu\nmake", "RUN set -eu\nmake", false},
		{"RUN <<EOF\nset -eu\nurl=https://example.com/a.tgz\nEOF", "RUN <<EOF\nset -eu\nurl=https://example.com/a.tgz\nEOF", false},
		{"RUN set -xu; PATH=/a:/b make", "RUN set -xu; PATH=/a:/b make", false},
		{"RUN sh -ceu 'PATH=/a:/b make'", "RUN sh -ceu 'PATH=/a:/b make'", false},
		{"RUN sort -nu\nPATH=/a:/b make", "RUN sort -nu\nPATH=/a:/b make", false},
		{"RUN curl -fsSLu \\\n  ci:abcd https://x", "RUN curl -fsSLu \\\n  ci:*** https://x", true},
		{"RUN x[pw]: y[password]=\\\"ab\ncd\\\"", "RUN x[pw]: ***", true},
		{`RUN x[pw]=\"\"y[password]=\"ab cd\" z`, "RUN x[pw]=*** z", true},
		{"RUN x --target x86_64-linux-gnu a:b", "RUN x --target x86_64-linux-gnu a:b", false},
		{"RUN x -linux-gnu a:b", "RUN x -linux-gnu a:b", false},
		{"RUN date -u +%H:%M", "RUN date -u +%H:%M", false},
		{"RUN x $(date -u +%H:%M)abcd", "RUN x $(date -u +%H:***", true},
		{`RUN date -u "+%Y-%m-%d %H:%M:%S" > /built`, `RUN date -u "+%Y-%m-%d %H:%M:%S" > /built`, false},
		{"RUN date -u +'%Y-%m-%dT%H:%M:%SZ'", "RUN date -u +'%Y-%m-%dT%H:%M:%SZ'", false},
		{`RUN echo "$(date -u +%H:%M)" > /built`, `RUN echo "$(date -u +%H:%M)" > /built`, false},
		{"RUN T=`date -u +%H:%M` make", "RUN T=`date -u +%H:%M` make", false},
		{"RUN update -u +a:abcd", "RUN update -u +a:***", true},
		{"RUN update -u +%H:%M", "RUN update -u +%H:***", true},
		{"RUN /opt/date -u +%H:%M", "RUN /opt/date -u +%H:***", true},
		{"RUN curl -u +a:abcd https://x", "RUN curl -u +a:*** https://x", true},
		{"RUN curl -u +%a:%b https://x", "RUN curl -u +%a:*** https://x", true},
		{"RUN curl -o date -u +a:abcd https://x", "RUN curl -o date -u +a:*** https://x", true},
		{"RUN curl -o date -u +%a:abcd https://x", "RUN curl -o date -u +%a:*** https://x", true},
		{"RUN curl -o date -u ci:abcd https://x", "RUN curl -o date -u ci:*** https://x", true},
		{"RUN curl -u $(date -u +%H:%M):abcd https://x", "RUN curl -u $(date -u +%H:*** https://x", true},
		{"RUN chown $(id -u):$(id -g) /x", "RUN chown $(id -u):$(id -g) /x", false},
		{`RUN chown "$(id -u):$(id -g)" /x`, `RUN chown "$(id -u):$(id -g)" /x`, false},
		{"RUN apt-get update && date -u +%H:%M > /x", "RUN apt-get update && date -u +%H:%M > /x", false},
		{"RUN make; date -u +%H:%M", "RUN make; date -u +%H:%M", false},
		{"RUN curl -o date -u +%ci:%abcd https://x", "RUN curl -o date -u +%ci:*** https://x", true},
		{"RUN curl -o date -u +%c:%d https://x", "RUN curl -o date -u +%c:*** https://x", true},
		{`RUN curl -o date -u "+%ci:%ab cd" https://x`, `RUN curl -o date -u "+%ci:***" https://x`, true},
		{`RUN curl -o date -u +%ci:%b" abcd" https://x`, "RUN curl -o date -u +%ci:*** https://x", true},
		{`RUN curl -o date -u '+%ci:%b'" abcd" https://x`, `RUN curl -o date -u '+%ci:***'*** https://x`, true},
		{`RUN echo $(date -u +%H:%M)" abcd"`, "RUN echo $(date -u +%H:***", true},
		{"RUN echo $(date -u +%H:%M", "RUN echo $(date -u +%H:***", true},
		{"RUN date -u +%H:%Mabcd", "RUN date -u +%H:***", true},
		{"RUN curl -u $(id -u):$(id -g)abcd https://x", "RUN curl -u $(id -u):*** https://x", true},
		{"RUN curl -u$(id -u):$(id -g)abcd https://x", "RUN curl -u$(id -u):*** https://x", true},
		{"RUN curl -u $(id -u):$(id -g):abcd https://x", "RUN curl -u $(id -u):*** https://x", true},
		{`RUN curl -u $(id -u):$(id -g)" abcd" https://x`, "RUN curl -u $(id -u):*** https://x", true},
		{`RUN sh -c '--user="ci:abcd"'`, `RUN sh -c '--user="ci:***"***`, true},
		{`RUN echo "$(date -u +%H:%M)" && chown "$(id -u):$(id -g)" /x`, `RUN echo "$(date -u +%H:%M)" && chown "$(id -u):$(id -g)" /x`, false},
		{`RUN echo "a" "$(date -u +%H:%M)"`, `RUN echo "a" "$(date -u +%H:***`, true},
		{`RUN X="$(curl -u "ci "$(date -u +%H:%M)" abcd" x)"`, `RUN X="$(curl -u "ci "$(date -u +%H:*** x)"`, true},
		{"RUN X=\"`curl -u \"ci \"$(date -u +%H:%M)\" abcd\" x`\"", "RUN X=\"`curl -u \"ci \"$(date -u +%H:*** x`\"", true},
		{`RUN X="${Y:-"ci "$(date -u +%H:%M)" abcd"}"`, `RUN X="${Y:-"ci "$(date -u +%H:***`, true},
		{"RUN cat <<EOF\ndon't $(curl -u 'ci '$(date -u +%H:%M)' abcd' x)\nEOF", "RUN cat <<EOF\ndon't $(curl -u 'ci '$(date -u +%H:*** x)\nEOF", true},
		{"RUN cat <<EOF\n5\" $(curl -u \"ci \"$(date -u +%H:%M)\" abcd\" x)\nEOF", "RUN cat <<EOF\n5\" $(curl -u \"ci \"$(date -u +%H:*** x)\nEOF", true},
		{`RUN X="$(curl -u "ci "$(id -u):$(id -g)" abcd" x)"`, `RUN X="$(curl -u "ci "$(id -u):*** x)"`, true},
		{`RUN curl -u ${Y:-"$(date -u +%H:%M)" abcd} x`, "RUN curl -u ${Y:***", true},
		{`RUN cd ${DIR} && chown "$(id -u):$(id -g)" /x`, `RUN cd ${DIR} && chown "$(id -u):$(id -g)" /x`, false},
		{`RUN echo \"$(id -u):$(id -g)" abcd"`, `RUN echo \"$(id -u):***`, true},
		{`RUN curl -u ""$(date -u +%H:%M)" abcd" https://x`, `RUN curl -u ""$(date -u +%H:*** https://x`, true},
		{"RUN curl -u \"\"`date -u +%H:%M`\" abcd\" https://x", "RUN curl -u \"\"`date -u +%H:*** https://x", true},
		{`RUN curl -u "ci "$(date -u +%H:%M)" abcd" https://x`, `RUN curl -u "ci "$(date -u +%H:*** https://x`, true},
		{`RUN curl -u ""$(id -u):$(id -g)" abcd" https://x`, `RUN curl -u ""$(id -u):*** https://x`, true},
		{`RUN curl -u 'ci'$(id -u):$(id -g)' abcd' https://x`, `RUN curl -u 'ci'$(id -u):*** https://x`, true},
		{`RUN echo "'" && curl -u ''$(id -u):$(id -g)' abcd' https://x`, `RUN echo "'" && curl -u ''$(id -u):*** https://x`, true},
		{`RUN echo \" && curl -u ""$(id -u):$(id -g)" abcd" https://x`, `RUN echo \" && curl -u ""$(id -u):*** https://x`, true},
		{"RUN # \"\ncurl -u \"\"$(id -u):$(id -g)\" abcd\" https://x", "RUN # \"\ncurl -u \"\"$(id -u):*** https://x", true},
		{"RUN curl -u $(id -u):abcd https://x", "RUN curl -u $(id -u):*** https://x", true},
		{"RUN gpg --recv-keys " + strings.Repeat("A1", 20) + " B2", "RUN gpg --recv-keys " + strings.Repeat("A1", 20) + " B2", false},
		{"RUN gpg --recv-key " + strings.Repeat("A1", 20), "RUN gpg --recv-key " + strings.Repeat("A1", 20), false},
		{"RUN gpg --recv-keys=0xABCD1234", "RUN gpg --recv-keys=0xABCD1234", false},
		{"RUN apt-key adv --recv-keys ABCD1234", "RUN apt-key adv --recv-keys ABCD1234", false},
		{"RUN apt-key adv --recv-keys abcdefgh", "RUN apt-key adv --recv-keys ***", true},
		{`RUN ["gpg", "--recv-keys", "ABCD1234"]`, `RUN ["gpg", "--recv-keys", "ABCD1234"]`, false},
		{`RUN gpg --recv-keys "$GPG_KEY"`, `RUN gpg --recv-keys "$GPG_KEY"`, false},
		{"RUN gpg --recv-keys ${key}", "RUN gpg --recv-keys ${key}", false},
		{"RUN gpg --recv-keys " + strings.Repeat("A1", 8), "RUN gpg --recv-keys " + strings.Repeat("A1", 8), false},
		{"RUN gpg --recv-keys " + strings.Repeat("A1", 16), "RUN gpg --recv-keys " + strings.Repeat("A1", 16), false},
		{"RUN gpg --recv-keys abcdefgh", "RUN gpg --recv-keys ***", true},
		{"RUN gpg --recv-keys=ABCD123", "RUN gpg --recv-keys=***", true},
		{"RUN gpg --recv-keys ${key:-abcd}", "RUN gpg --recv-keys ***", true},
		{"RUN gpg --recv-keys $key-abcd", "RUN gpg --recv-keys ***", true},
		{`RUN ["gpg", "--recv-keys", "abcdefgh"]`, `RUN ["gpg", "--recv-keys", "***"]`, true},
		{"RUN tool --send-keys abcd", "RUN tool --send-keys ***", true},
	}
	for _, tt := range tests {
		var withheld bool
		got := scrubber{}.text(tt.in, &withheld)
		if got != tt.want || withheld != tt.matched {
			t.Errorf("text(%q) = %q, %v, want %q, %v", tt.in, got, withheld, tt.want, tt.matched)
		}
		var again bool
		if twice := (scrubber{}).text(got, &again); twice != got || again != tt.matched {
			t.Errorf("text(%q) = %q, %v, want it unchanged and %v", got, twice, again, tt.matched)
		}
	}
}

func TestPasswordAfterQuotedUser(t *testing.T) {
	var withheld bool
	if got := (scrubber{}).text(`RUN curl "-uci":SEKRET12 https://x`, &withheld); strings.Contains(got, "SEKRET12") || !withheld {
		t.Errorf("text() = %q, %v, want no password and true", got, withheld)
	}
}

func recordWith(tb testing.TB, attrs map[string]string, ops ...map[string]any) *Record {
	tb.Helper()
	steps := make([]step, len(ops))
	for i, op := range ops {
		steps[i] = step{id: fmt.Sprint("step", i), op: opJSON(tb, op), vertex: -1}
	}
	return &Record{&recordData{attrs: attrs, builds: []build{{platform: "linux/amd64", steps: steps}}}}
}

func TestRedactOps(t *testing.T) {
	const value = "ichnos-fake-known-value"
	big := json.Number("123456789012345678901234567890")
	authID := "git-auth-id"
	rec := recordWith(t,
		map[string]string{"build-arg:API_TOKEN": value, "build-arg:MODE": "fast"},
		map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{
			"args": []any{"/bin/sh", "-c", "echo " + value},
			"env":  []any{"PATH=/bin", "NOVALUE", "EMPTY=", "A=b=c", "API_TOKEN=x=y", "SESSION_COOKIE=", "short=" + value},
		}}}},
		map[string]any{"Op": map[string]any{"file": map[string]any{"actions": []any{map[string]any{
			"Action": map[string]any{"copy": map[string]any{"src": "/" + value + "/app.txt", "dest": "/app/", "mode": big}},
		}}}}},
		map[string]any{"Op": map[string]any{"source": map[string]any{
			"identifier": "docker-image://docker.io/library/alpine:" + value,
			"attrs": map[string]any{
				"git.authtokensecret": authID,
				"local.sharedkeyhint": "context",
				"token":               map[string]any{"nested": value, "list": []any{value}},
			},
		}}},
		map[string]any{"Op": map[string]any{"source": map[string]any{"identifier": "https://example.com/" + value + ".tgz"}}},
		map[string]any{"Op": map[string]any{"source": map[string]any{"identifier": "local://context"}}},
		nil,
	)
	got := mustRedact(t, rec)
	ops := make([]any, len(got.builds[0].steps))
	var withheld []bool
	for i, s := range got.builds[0].steps {
		ops[i] = opTree(t, s.op)
		withheld = append(withheld, s.withheld)
	}
	if dump := dumpRedacted(got); strings.Contains(dump, value) {
		t.Errorf("redact() kept the known value: %s", dump)
	}
	if want := []bool{true, true, true, true, false, false}; !slices.Equal(withheld, want) {
		t.Errorf("withheld = %v, want %v", withheld, want)
	}
	env := dig(t, ops[0], "Op", "exec", "meta", "env")
	if want := []any{"PATH=/bin", "NOVALUE", "EMPTY=", "A=b=c", "API_TOKEN=***", "SESSION_COOKIE=", "short=***"}; !reflect.DeepEqual(env, want) {
		t.Errorf("env = %q, want %q", env, want)
	}
	copyOp := asMap(dig(t, ops[1], "Op", "file", "actions", 0, "Action", "copy"))
	if copyOp["mode"] != big || copyOp["src"] != "/***/app.txt" {
		t.Errorf("copy = %v, want mode %v and src /***/app.txt", copyOp, big)
	}
	attrs := asMap(dig(t, ops[2], "Op", "source", "attrs"))
	if attrs["git.authtokensecret"] != authID || attrs["local.sharedkeyhint"] != "context" || attrs["token"] != withheldValue {
		t.Errorf("attrs = %v, want allowed keys kept and the token subtree withheld", attrs)
	}
	if op := got.builds[0].steps[5].op; op != nil {
		t.Errorf("nil op = %s, want nil", op)
	}
	wantArgs := []buildArg{{name: "API_TOKEN", withheld: true}, {name: "MODE", value: "fast"}}
	if !reflect.DeepEqual(got.buildArgs, wantArgs) {
		t.Errorf("buildArgs = %+v, want %+v", got.buildArgs, wantArgs)
	}
}

func TestRedactOpEdges(t *testing.T) {
	const value = "ichnos-fake-collision"
	rec := recordWith(t,
		map[string]string{"build-arg:API_TOKEN": value},
		map[string]any{"Op": map[string]any{"a" + value: "first", "a***": "second"}},
		map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"env": "NOT_A_LIST"}}}},
	)
	got := mustRedact(t, rec)
	collided := got.builds[0].steps[0]
	if want := map[string]any{"Op": map[string]any{"a***": "second"}}; !reflect.DeepEqual(opTree(t, collided.op), want) || !collided.withheld {
		t.Errorf("op with colliding keys = %s, withheld %v, want %v, true", collided.op, collided.withheld, want)
	}
	if env := dig(t, opTree(t, got.builds[0].steps[1].op), "Op", "exec", "meta", "env"); env != "NOT_A_LIST" {
		t.Errorf("env that is not a list = %v, want it kept", env)
	}
}

func TestRedactOpStream(t *testing.T) {
	const value = "ichnos-fake-stream"
	clean := `{"args":["a \u0026\u0026 b","\u00e9"],"big":123456789012345678901234567890,"exp":1.5e300,"neg":-0,"t":true,"n":null,"e":{},"l":[]}`
	tests := []struct {
		name, op, want string
		wantWithheld   bool
	}{
		{"clean bytes kept", clean, clean, false},
		{"duplicate names each redacted", `{"env":["API_TOKEN=one"],"env":["API_TOKEN=two"]}`, `{"env":["API_TOKEN=***"],"env":["API_TOKEN=***"]}`, true},
		{"renamed member left out", `{"a` + value + `":"x","b":"y"}`, `{"b":"y"}`, true},
		{"scrubbed string encoded again", `{"s":"q\"` + value + `\\\u00e9"}`, "{\"s\":\"q\\\"***\\\\\u00e9\"}", true},
		{"credential name with an object value", `{"token":{"a":[1,2]},"k":"v"}`, `{"token":"***","k":"v"}`, true},
		{"known value deep inside", strings.Repeat(`{"a":[`, 200) + `"` + value + `"` + strings.Repeat(`]}`, 200), strings.Repeat(`{"a":[`, 200) + `"***"` + strings.Repeat(`]}`, 200), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &Record{&recordData{
				attrs:  map[string]string{"build-arg:API_TOKEN": value},
				builds: []build{{steps: []step{{op: jsontext.Value(tt.op)}}}},
			}}
			got := mustRedact(t, rec).builds[0].steps[0]
			if string(got.op) != tt.want || got.withheld != tt.wantWithheld {
				t.Errorf("redact() of %s = %s, withheld %v, want %s, %v", tt.op, got.op, got.withheld, tt.want, tt.wantWithheld)
			}
		})
	}
}

func TestRedactLongStrings(t *testing.T) {
	long := strings.Repeat("x", maxStringBytes+1)
	var withheld bool
	if got := (scrubber{}).str(long, &withheld); got != withheldValue || !withheld {
		t.Errorf("str() of %d bytes = %d bytes, withheld %v, want %q, true", len(long), len(got), withheld, withheldValue)
	}
	withheld = false
	if got := (scrubber{}).str(long[1:], &withheld); got != long[1:] || withheld {
		t.Errorf("str() of %d bytes changed it, withheld %v", len(long)-1, withheld)
	}
	rec := &Record{&recordData{builds: []build{{steps: []step{{op: jsontext.Value(`{"a":"` + long + `","b":"y"}`)}}}}}}
	got := mustRedact(t, rec).builds[0].steps[0]
	if string(got.op) != `{"a":"***","b":"y"}` || !got.withheld {
		t.Errorf("redact() of a step with a long string = %.40s, withheld %v, want it withheld", got.op, got.withheld)
	}
}

func TestRedactOpTruncated(t *testing.T) {
	const value = "ichnos-fake-truncated"
	op := `{"Op":{"exec":{"meta":{"args":["sh","-c","` + value + `"],"env":["API_TOKEN=` + value + `",["x"],{"env":[1]}],` +
		`"proxy_env":{"http_proxy":"u:p@h"}},"mounts":[{"token":{"a":1}}]},"file":{"actions":[{"mkfile":{"data":"YQ=="}}]},` +
		`"build":{"def":"x"},"n":1}}`
	if !jsontext.Value(op).IsValid() {
		t.Fatalf("test definition is not valid JSON")
	}
	for i := range len(op) {
		rec := &Record{&recordData{
			attrs:  map[string]string{"build-arg:API_TOKEN": value},
			builds: []build{{steps: []step{{op: jsontext.Value(op[:i])}}}},
		}}
		_, err := redact(t.Context(), rec)
		if !errors.Is(err, ErrMalformedRecord) || strings.Contains(err.Error(), value) || strings.Contains(err.Error(), "Op") {
			t.Fatalf("redact() of the first %d bytes error = %v, want ErrMalformedRecord with no record bytes", i, err)
		}
	}
}

// distinctNames returns n object members with distinct names, each followed
// by a comma.
func distinctNames(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `"a%d":0,`, i)
	}
	return b.String()
}

// TestRedactOpMemory checks that redaction streams a step definition
// instead of decoding it into maps and slices, which would allocate tens of
// times its size for these shapes.
func TestRedactOpMemory(t *testing.T) {
	const value = "ichnos-fake-memory"
	for _, tt := range []struct{ name, body string }{
		{"many objects", strings.Repeat(`{"":0},`, 300_000) + "{}"},
		{"many distinct names", "{" + distinctNames(300_000) + `"b":0}`},
		{"many strings", strings.Repeat(`"x",`, 500_000) + `"x"`},
		{"one long URL query", `"https://h/?` + strings.Repeat("a&", 2_000_000) + `a"`},
		{"one long string just under the limit", `"https://h/?` + strings.Repeat("a=&", (maxStringBytes-20)/3) + `"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			op := jsontext.Value(`{"Op":{"x":[` + tt.body + `]}}`)
			rec := &Record{&recordData{
				attrs:  map[string]string{"build-arg:API_TOKEN": value},
				builds: []build{{steps: []step{{op: op}}}},
			}}
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			mustRedact(t, rec)
			runtime.ReadMemStats(&after)
			if ratio := float64(after.TotalAlloc-before.TotalAlloc) / float64(len(op)); ratio > 10 {
				t.Errorf("redact() allocated %.1f times the size of the step definition, want at most 10", ratio)
			}
		})
	}
}

func TestRedactProxies(t *testing.T) {
	const proxy = "u:pw@proxy.example"
	rec := recordWith(t,
		map[string]string{"build-arg:http_proxy": proxy + ":3128", "build-arg:NO_PROXY": "localhost"},
		map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{
			"env": []any{"HTTP_PROXY=" + proxy + ":3128", "HTTPS_PROXY=http://" + proxy, "NO_PROXY=localhost"},
			"proxy_env": map[string]any{
				"http_proxy": proxy + ":3128", "https_proxy": "http://" + proxy, "no_proxy": "localhost,.example",
			},
		}}}},
	)
	got := mustRedact(t, rec)
	wantArgs := []buildArg{{name: "NO_PROXY", value: "localhost"}, {name: "http_proxy", value: "***@proxy.example:3128", withheld: true}}
	if !reflect.DeepEqual(got.buildArgs, wantArgs) {
		t.Errorf("buildArgs = %+v, want %+v", got.buildArgs, wantArgs)
	}
	meta := dig(t, opTree(t, got.builds[0].steps[0].op), "Op", "exec", "meta")
	wantEnv := []any{"HTTP_PROXY=***@proxy.example:3128", "HTTPS_PROXY=http://***@proxy.example", "NO_PROXY=localhost"}
	if env := dig(t, meta, "env"); !reflect.DeepEqual(env, wantEnv) {
		t.Errorf("env = %q, want %q", env, wantEnv)
	}
	wantProxy := map[string]any{"http_proxy": "***@proxy.example:3128", "https_proxy": "http://***@proxy.example", "no_proxy": "localhost,.example"}
	if proxy := dig(t, meta, "proxy_env"); !reflect.DeepEqual(proxy, wantProxy) {
		t.Errorf("proxy_env = %v, want %v", proxy, wantProxy)
	}
	if !got.builds[0].steps[0].withheld {
		t.Error("step with a proxy password is not withheld")
	}
}

// TestRedactWithholdsUnsettledString checks that a string whose marks do
// not settle within the rereads allowed is withheld whole.
func TestRedactWithholdsUnsettledString(t *testing.T) {
	const x = "?TOKEN:="
	for _, tt := range []struct {
		rereads int
		want    string
	}{
		{0, withheldValue},
		{1, withheldValue},
		{2, "?***"},
		{maxRereads, "?***"},
	} {
		var withheld bool
		if got := (scrubber{}).scrubWithin(x, &withheld, proxyRules, tt.rereads); got != tt.want || !withheld {
			t.Errorf("scrubWithin(%q) with %d rereads = %q, %v, want %q, true", x, tt.rereads, got, withheld, tt.want)
		}
	}
}

// TestRedactUserWithheldWhole checks that a user:password value that cannot
// be split safely is withheld whole, and stays so: one whose quote does not
// close, one with white space before its colon, and one whose only colon is
// escaped.
func TestRedactUserWithheldWhole(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{`RUN curl -u "ci:ab https://x`, "RUN curl -u ***"},
		{`RUN curl -u "c i:ab" https://x`, "RUN curl -u *** https://x"},
		{`RUN curl -u" --password x:"`, "RUN curl -u***"},
		{`RUN date -u "+%H:%M`, "RUN date -u ***"},
		{`RUN curl -u ci\:ab https://x`, "RUN curl -u *** https://x"},
		{`RUN curl -u ""$(date -u +%s)" ci:abcd" https://x`, `RUN curl -u ""$(date -u *** https://x`},
		{"RUN curl -u ci`\n:abcd https://x", "RUN curl -u *** https://x"},
		{"RUN X=`curl -u ci\\:ab`\nRUN a:b", "RUN X=`curl -u *** a:b"},
	} {
		var withheld bool
		got := scrubber{}.text(tt.in, &withheld)
		if got != tt.want || !withheld {
			t.Errorf("text(%q) = %q, %v, want %q, true", tt.in, got, withheld, tt.want)
		}
		if again := (scrubber{}).text(got, &withheld); again != got {
			t.Errorf("text(%q) = %q, want it unchanged", got, again)
		}
	}
}

// TestRedactExecArgs checks that an argument after an option that takes a
// credential is redacted, when the two are separate arguments.
func TestRedactExecArgs(t *testing.T) {
	tests := []struct {
		args     []any
		want     []any
		withheld bool
	}{
		{[]any{"docker", "login", "--password", "ab cd", "registry.example"}, []any{"docker", "login", "--password", "***", "registry.example"}, true},
		{[]any{"curl", "-u", "ci:abcd", "https://x.example/"}, []any{"curl", "-u", "ci:***", "https://x.example/"}, true},
		{[]any{"curl", "-u", "ci", "https://x.example/"}, []any{"curl", "-u", "ci", "https://x.example/"}, false},
		{[]any{"curl", "-U", "ci:abcd", "https://x.example/"}, []any{"curl", "-U", "ci:***", "https://x.example/"}, true},
		{[]any{"curl", "-uci:abcd", "https://x.example/"}, []any{"curl", "-uci:***", "https://x.example/"}, true},
		{[]any{"tool", "--password", "--verbose"}, []any{"tool", "--password", "--verbose"}, false},
		{[]any{"tool", "--password", json.Number("1"), "abcd"}, []any{"tool", "--password", json.Number("1"), "abcd"}, false},
		{[]any{"curl", "-fsSLu", "ci:ab cd", "https://x.example/"}, []any{"curl", "-fsSLu", "ci:***", "https://x.example/"}, true},
		{[]any{"curl", "--user=ci:abcd"}, []any{"curl", "--user=ci:***"}, true},
		{[]any{"curl", "-d", `{"password":"ab cd"}`}, []any{"curl", "-d", `{"password":"***"}`}, true},
		{[]any{"sh", "-c", `curl -d "{\"password\":\"ab cd\"}" x`}, []any{"sh", "-c", `curl -d "{\"password\":\"***\"}" x`}, true},
		{[]any{"sh", "-c", `curl -su "ci:ab cd" x`}, []any{"sh", "-c", `curl -su "ci:***" x`}, true},
		{[]any{"php", "-r", `f(['password' => 'ab cd']);`}, []any{"php", "-r", `f(['password' => '***']);`}, true},
		{[]any{"python", "-c", `os.environ["API_TOKEN"] = "ab cd"`}, []any{"python", "-c", `os.environ["API_TOKEN"] = "***"`}, true},
		{[]any{"curl", "-d", "user[password]=abcd"}, []any{"curl", "-d", "user[password]=***"}, true},
		{[]any{"pwsh", "-c", "tool --password `\n  abcd"}, []any{"pwsh", "-c", "tool --password `\n  ***"}, true},
		{[]any{"sh", "-c", "date -u +%H:%M"}, []any{"sh", "-c", "date -u +%H:%M"}, false},
		{[]any{"sh", "-ceu", "PATH=/a:/b make"}, []any{"sh", "-ceu", "PATH=/a:/b make"}, false},
		{[]any{"sh", "-c", "update -u +a:abcd"}, []any{"sh", "-c", "update -u +a:***"}, true},
		{[]any{"sh", "-c", "chown $(id -u):$(id -g) /x"}, []any{"sh", "-c", "chown $(id -u):$(id -g) /x"}, false},
		{[]any{"gpg", "--recv-keys", "ABCD1234"}, []any{"gpg", "--recv-keys", "ABCD1234"}, false},
		{[]any{"gpg", "--recv-keys", "abcdefgh"}, []any{"gpg", "--recv-keys", "***"}, true},
		{[]any{"curl", "-o", "date", "-u", "+%ci:%abcd"}, []any{"curl", "-o", "date", "-u", "+%ci:***"}, true},
	}
	for _, tt := range tests {
		st := mustRedact(t, recordWith(t, nil, map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"args": tt.args}}}})).builds[0].steps[0]
		if got := dig(t, opTree(t, st.op), "Op", "exec", "meta", "args"); !reflect.DeepEqual(got, tt.want) || st.withheld != tt.withheld {
			t.Errorf("args %q = %q, withheld %v, want %q, %v", tt.args, got, st.withheld, tt.want, tt.withheld)
		}
	}
}

// TestRedactProxyPasswords checks that a proxy setting loses its whole user
// information when its password holds a raw /, ? or #, which would end it
// in another URL.
func TestRedactProxyPasswords(t *testing.T) {
	proxy, env := scrubber.proxy, scrubber.envEntry
	tests := []struct {
		redact   func(scrubber, string, *bool) string
		in       string
		want     string
		withheld bool
	}{
		{proxy, "alice:pa/ss@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, "alice:pa?ss@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, "alice:pa#ss@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, "alice:12/34@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, "alice:p@s/s@proxy.example:3128/", "***@proxy.example:3128/", true},
		{proxy, "http://alice:12/34@proxy.example:3128", "http://***@proxy.example:3128", true},
		{proxy, "HTTP://alice:pa://ss@proxy.example:3128", "HTTP://***@proxy.example:3128", true},
		{proxy, "bob://secret@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, "alice:pa'ss@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, `http://alice:pa"ss@proxy.example:3128`, "http://***@proxy.example:3128", true},
		{proxy, "alice:pa<s s>@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, " alice:pa/ss@proxy.example:3128", "***@proxy.example:3128", true},
		{proxy, "SOCKS5H://alice:pa/ss@proxy.example:1080", "SOCKS5H://***@proxy.example:1080", true},
		{proxy, "\u017focks5://alice@proxy.example:1080", "***@proxy.example:1080", true},
		{proxy, "proxy.example:3128", "proxy.example:3128", false},
		{proxy, "http://proxy.example:3128/", "http://proxy.example:3128/", false},
		{env, "HTTPS_PROXY=http://alice:pa/ss@proxy.example:3128", "HTTPS_PROXY=http://***@proxy.example:3128", true},
		{env, "HTTP_PROXY=alice:pa://ss@proxy.example:3128", "HTTP_PROXY=***@proxy.example:3128", true},
		{env, "https_proxy=alice:12/34@proxy.example:3128/", "https_proxy=***@proxy.example:3128/", true},
		{env, "HTTP_PROXY=bob://secret@proxy.example:3128", "HTTP_PROXY=***@proxy.example:3128", true},
		{env, "HTTPS_PROXY=http://alice:pa'ss@proxy.example:3128", "HTTPS_PROXY=http://***@proxy.example:3128", true},
		{env, "NO_PROXY=localhost,.example.com,10.0.0.0/8", "NO_PROXY=localhost,.example.com,10.0.0.0/8", false},
	}
	for _, tt := range tests {
		var withheld bool
		if got := tt.redact(scrubber{}, tt.in, &withheld); got != tt.want || withheld != tt.withheld {
			t.Errorf("redact(%q) = %q, %v, want %q, %v", tt.in, got, withheld, tt.want, tt.withheld)
		}
	}
}

func TestRedactFileData(t *testing.T) {
	clean := base64.StdEncoding.EncodeToString([]byte("#!/bin/sh\necho ready\n"))
	for _, tt := range []struct {
		name         string
		data         any
		want         any
		wantWithheld bool
	}{
		{"clean", clean, clean, false},
		{"assignment", base64.StdEncoding.EncodeToString([]byte("API_TOKEN=abcd\n")), base64.StdEncoding.EncodeToString([]byte("API_TOKEN=***\n")), true},
		{"not base64", "not base64!", withheldValue, true},
		{"not a string", json.Number("5"), json.Number("5"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := mustRedact(t, recordWith(t, nil, map[string]any{"Op": map[string]any{"file": map[string]any{"actions": []any{
				map[string]any{"Action": map[string]any{"mkfile": map[string]any{"path": "/run.sh", "data": tt.data}}},
			}}}}, map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{
				"proxy_env": map[string]any{"http_proxy": json.Number("5")},
			}}}}))
			step := got.builds[0].steps[0]
			if data := dig(t, opTree(t, step.op), "Op", "file", "actions", 0, "Action", "mkfile", "data"); data != tt.want || step.withheld != tt.wantWithheld {
				t.Errorf("data = %v, withheld %v, want %v, %v", data, step.withheld, tt.want, tt.wantWithheld)
			}
			if proxy := dig(t, opTree(t, got.builds[0].steps[1].op), "Op", "exec", "meta", "proxy_env", "http_proxy"); proxy != json.Number("5") {
				t.Errorf("proxy that is not a string = %v, want it kept", proxy)
			}
		})
	}
}

func TestRedactFileDataHoldingKnownValue(t *testing.T) {
	const value = "000="
	rec := recordWith(t, map[string]string{"build-arg:API_TOKEN": value},
		map[string]any{"Op": map[string]any{"file": map[string]any{"actions": []any{
			map[string]any{"Action": map[string]any{"mkfile": map[string]any{"path": "/f", "data": "AAA" + value}}},
		}}}},
	)
	step := mustRedact(t, rec).builds[0].steps[0]
	if data := dig(t, opTree(t, step.op), "Op", "file", "actions", 0, "Action", "mkfile", "data"); data != withheldValue || !step.withheld {
		t.Errorf("data = %v, withheld %v, want %q, true", data, step.withheld, withheldValue)
	}
}

func TestRedactFileDataEncodedAgainHoldingKnownValue(t *testing.T) {
	rec := recordWith(t, map[string]string{"build-arg:API_TOKEN": "000qKio"},
		map[string]any{"Op": map[string]any{
			"exec": map[string]any{"meta": map[string]any{"env": []any{"TOKEN=cdef"}}},
			"file": map[string]any{"actions": []any{
				map[string]any{"Action": map[string]any{"mkfile": map[string]any{"data": "001jZGVm"}}},
			}},
		}},
	)
	step := mustRedact(t, rec).builds[0].steps[0]
	if data := dig(t, opTree(t, step.op), "Op", "file", "actions", 0, "Action", "mkfile", "data"); data != withheldValue {
		t.Errorf("data = %v, want %q", data, withheldValue)
	}
}

func TestRedactKnownValueLimits(t *testing.T) {
	values := func(n, size int) map[string]string {
		attrs := make(map[string]string, n)
		for i := range n {
			id := fmt.Sprintf("%08d", i)
			attrs["build-arg:TOKEN_"+id] = strings.Repeat("v", size-len(id)) + id
		}
		return attrs
	}
	over := values(128, 8<<10)
	over["build-arg:TOKEN_EXTRA"] = "abcd"
	same := map[string]string{}
	short := map[string]string{}
	for i := range 20_000 {
		same[fmt.Sprintf("build-arg:TOKEN_%d", i)] = strings.Repeat("s", 8<<10)
		short[fmt.Sprintf("build-arg:TOKEN_%d", i)] = fmt.Sprintf("%c%c%c", 'a'+i%26, 'a'+i/26%26, 'a'+i/676%26)
	}
	for _, tt := range []struct {
		name    string
		attrs   map[string]string
		wantErr func(error) bool
	}{
		{"total at the limit", values(128, 8<<10), nil},
		{"total over the limit", over, isLimit("bytes of credential values")},
		{"one value at the limit", values(1, maxKnownBytes), nil},
		{"one value over the limit", values(1, maxKnownBytes+1), isLimit("bytes of credential values")},
		{"many small values", values(20_000, 8), nil},
		{"a repeated value counts once", same, nil},
		{"short values do not count", short, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := redact(t.Context(), &Record{&recordData{attrs: tt.attrs}})
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("redact() error = %v, want nil", err)
				}
				return
			}
			if !tt.wantErr(err) {
				t.Fatalf("redact() error = %v, want a different error", err)
			}
		})
	}
}

func TestRedactOverlappingValues(t *testing.T) {
	rec := recordWith(t, map[string]string{"build-arg:API_TOKEN": "abcd", "build-arg:OTHER_TOKEN": "cdefgh"},
		map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"args": []any{"x abcdefgh y cdefgh abcd"}}}}},
	)
	args := dig(t, opTree(t, mustRedact(t, rec).builds[0].steps[0].op), "Op", "exec", "meta", "args")
	if want := []any{"x *** y *** ***"}; !reflect.DeepEqual(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
}

func TestRedactKeepsFlagValuesInOtherSteps(t *testing.T) {
	const name = "AUTH_ENABLED"
	for _, source := range []string{"build argument", "environment variable"} {
		for _, tt := range []struct {
			value string
			kept  bool
		}{
			{"true", true},
			{"FALSE", true},
			{"Enabled", true},
			{"disabled", true},
			{"Disable", true},
			{"enable", true},
			{"true-ish", false},
			{"fal\u017fe", false},
			{"di\u017fabled", false},
		} {
			t.Run(source+" "+tt.value, func(t *testing.T) {
				cmd := "npm config set strict-ssl=" + tt.value
				var attrs map[string]string
				var env []any
				if source == "build argument" {
					attrs = map[string]string{"build-arg:" + name: tt.value}
				} else {
					env = []any{name + "=" + tt.value}
				}
				rec := recordWith(t, attrs,
					map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"env": env}}}},
					map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"args": []any{"/bin/sh", "-c", cmd}}}}},
				)
				rec.builds[0].steps[1].text = "RUN " + cmd
				got := mustRedact(t, rec)
				st := got.builds[0].steps[1]
				wantCmd := cmd
				if !tt.kept {
					wantCmd = "npm config set strict-ssl=***"
				}
				if args := dig(t, opTree(t, st.op), "Op", "exec", "meta", "args"); !reflect.DeepEqual(args, []any{"/bin/sh", "-c", wantCmd}) {
					t.Errorf("args = %q, want the command %q", args, wantCmd)
				}
				if st.text != "RUN "+wantCmd || st.withheld == tt.kept {
					t.Errorf("text = %q, withheld = %v, want %q, %v", st.text, st.withheld, "RUN "+wantCmd, !tt.kept)
				}
				if source == "build argument" {
					if want := []buildArg{{name: name, withheld: true}}; !reflect.DeepEqual(got.buildArgs, want) {
						t.Errorf("buildArgs = %+v, want %+v", got.buildArgs, want)
					}
				} else if env := dig(t, opTree(t, got.builds[0].steps[0].op), "Op", "exec", "meta", "env"); !reflect.DeepEqual(env, []any{name + "=***"}) {
					t.Errorf("env = %q, want the value withheld", env)
				}
			})
		}
	}
}

func TestRedactScrubLongestFirst(t *testing.T) {
	rec := recordWith(t,
		map[string]string{"build-arg:API_TOKEN": "abcd", "build-arg:LONG_TOKEN": "abcdefgh", "build-arg:SHORT_TOKEN": "abc"},
		map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{"args": []any{"x abcdefgh abcd abc"}}}}},
	)
	got := mustRedact(t, rec)
	args := dig(t, opTree(t, got.builds[0].steps[0].op), "Op", "exec", "meta", "args")
	if want := []any{"x *** *** abc"}; !reflect.DeepEqual(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
}

func TestRedactAttributes(t *testing.T) {
	tests := []struct {
		name        string
		attrs       map[string]string
		wantImports []cacheType
		wantNoCache noCacheSetting
	}{
		{"no import", map[string]string{}, nil, noCacheSetting{}},
		{"local", map[string]string{"cache-imports": `[{"Type":"local","Attrs":{}}]`}, []cacheType{cacheLocal}, noCacheSetting{}},
		{
			"every type",
			map[string]string{"cache-imports": `[{"Type":"registry"},{"Type":"gha"},{"Type":"s3"},{"Type":"azblob"},{"Type":"local"},{"Type":"other"}]`},
			[]cacheType{cacheRegistry, cacheGHA, cacheS3, cacheAzblob, cacheLocal, cacheUnknown},
			noCacheSetting{},
		},
		{"unreadable", map[string]string{"cache-imports": "{"}, []cacheType{cacheUnknown}, noCacheSetting{}},
		{"empty string", map[string]string{"cache-imports": ""}, []cacheType{cacheUnknown}, noCacheSetting{}},
		{"empty list", map[string]string{"cache-imports": "[]"}, []cacheType{}, noCacheSetting{}},
		{"no-cache for every stage", map[string]string{"no-cache": ""}, nil, noCacheSetting{set: true}},
		{"no-cache for stages", map[string]string{"no-cache": "builder,final"}, nil, noCacheSetting{set: true, stages: "builder,final"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mustRedact(t, &Record{&recordData{attrs: tt.attrs}})
			if !reflect.DeepEqual(got.imports, tt.wantImports) || got.noCache != tt.wantNoCache {
				t.Errorf("imports, noCache = %v, %+v, want %v, %+v", got.imports, got.noCache, tt.wantImports, tt.wantNoCache)
			}
		})
	}
}

func TestRedactVertexKinds(t *testing.T) {
	var vs []vertex
	for _, kind := range []vertexKind{kindStep, kindInternal, kindImport, kindExport} {
		vs = append(vs, vertex{digest: "sha256:" + kind.String(), kind: kind, cached: true})
	}
	got := mustRedact(t, &Record{&recordData{vertices: vs}})
	for i, v := range vs {
		if got.vertices[i].kind != v.kind || !got.vertices[i].cached {
			t.Errorf("redact() of a vertex of kind %v = %+v, want the same kind", v.kind, got.vertices[i])
		}
	}
	if strings.Contains(dumpRedacted(got), "sha256:") {
		t.Errorf("redact() kept a vertex digest")
	}
}

// TestScrubReadsWithValuesRemoved checks that the rules read a string with
// its known values and fragments removed before they read it as it is. A
// quote or an @ in a value would otherwise read as syntax, and the span the
// rules mark from it would cover the TOKEN= or the ? that the second reading
// needs, which leaves the rest of the credential.
func TestScrubReadsWithValuesRemoved(t *testing.T) {
	for _, tt := range []struct {
		known, in, want string
		r               ruleSet
	}{
		{`ab"cd`, `RUN TOKEN="ab"cd correct horse battery" make`, `RUN TOKEN=*** make`, textRules},
		{`zzab"cdefg`, `RUN TOKEN="ab"cdefg correct horse battery" make`, `RUN TOKEN=*** make`, textRules},
		{
			"p@ss", "HTTPS_PROXY=http://proxy.example:3128/?user=p@ss&Expires=1730000000&Signature=abcdef0123",
			"HTTPS_PROXY=http://***&Expires=***&Signature=***", envRules,
		},
		{
			"zzp@ssw0rd9", "HTTPS_PROXY=http://proxy.example:3128/?user=p@ssw0rd9&Signature=abcdef0123",
			"HTTPS_PROXY=http://***&Signature=***", envRules,
		},
	} {
		s, err := newScrubber(&Record{&recordData{attrs: map[string]string{"build-arg:API_TOKEN": tt.known}}})
		if err != nil {
			t.Fatal(err)
		}
		var withheld bool
		if got := s.scrub(tt.in, &withheld, tt.r); got != tt.want || !withheld {
			t.Errorf("scrub(%q) with %q = %q, %v, want %q", tt.in, tt.known, got, withheld, tt.want)
		}
	}
}

// TestRedactFragments checks that every run of 8 bytes of a known value of
// 8 bytes or more is removed from a string, in plain text, in a path list
// and in base64 data, and that a shorter value is removed only whole. The
// rules read a string again with its fragments removed, as with whole
// values, because a fragment can split what they look for, as a / in a
// password splits a URL.
func TestRedactFragments(t *testing.T) {
	const (
		planted = "ichnos-fake-token-123456"
		short   = "abcdef1"
		slashed = "pa/ssword-1234"
		copied  = "a\u00a923456789"
		accent  = "a1234567\u00e8"
	)
	s, err := newScrubber(&Record{&recordData{attrs: map[string]string{"build-arg:API_TOKEN": planted, "build-arg:NPM_TOKEN": short, "build-arg:GH_TOKEN": slashed, "build-arg:GITLAB_TOKEN": copied, "build-arg:QUAY_TOKEN": accent}}})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"x ichnos-fake-token-12345 y":        "x *** y",
		"chnos-fake-token-123456":            "***",
		"/fake-token/x":                      "/***/x",
		"token-1 and token-12":               "token-1 and ***",
		"abcdef abcdef1 bcdef1":              "abcdef *** bcdef1",
		"https://h.example/f":                "https://h.example/f",
		"ichnos-fake-token-123456-xyz":       "***-xyz",
		"https://u:a/ssword-1234@h.example/": "https://***@h.example/",
		"X\u00e923456789":                    "X***",
		"X1234567\u00e9Y":                    "X***Y",
	} {
		var withheld bool
		if got := s.str(in, &withheld); got != want || withheld != (got != in) || !utf8.ValidString(got) {
			t.Errorf("str(%q) = %q, %v, want %q", in, got, withheld, want)
		}
	}
	var withheld bool
	if got := s.stringList(`["a","fake-token"]`, &withheld); got != withheldValue || !withheld {
		t.Errorf("stringList() of a fragment = %q, %v, want it withheld", got, withheld)
	}
	enc := base64.StdEncoding.EncodeToString([]byte("echo fake-token-12 > /x"))
	withheld = false
	got := s.encoded(enc, &withheld)
	data, err := base64.StdEncoding.DecodeString(got)
	if err != nil || string(data) != "echo *** > /x" || !withheld {
		t.Errorf("encoded() of a fragment = %q, %v, want echo *** > /x", data, withheld)
	}
}

// TestRedactPathLists checks the source attributes that hold a JSON list in
// a string: each element is redacted on its own, and a known value, even one
// that encoding/json escaped or that spans elements, withholds the list.
func TestRedactPathLists(t *testing.T) {
	const (
		planted = "ichnos-fake-path&value"
		split   = `ichnos-fake-path","value`
		spaced  = `ichnos-fake-path", "spaced`
		slash   = `ichnos-fake-sec\","ret`
		quote   = `ichnos-fake-quo"","ret`
		parts   = `ab\","cd\","ef`
	)
	s, err := newScrubber(&Record{&recordData{attrs: map[string]string{
		"build-arg:API_TOKEN": planted, "build-arg:NPM_TOKEN": split, "build-arg:GH_TOKEN": spaced,
		"build-arg:GIT_TOKEN": slash, "build-arg:PYPI_TOKEN": quote, "build-arg:NUGET_TOKEN": parts,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		in, want string
		withheld bool
	}{
		{`["a","b"]`, `["a","b"]`, false},
		{`[ "a" , "\u0062" ]`, `[ "a" , "\u0062" ]`, false},
		{`[]`, `[]`, false},
		{`null`, `null`, false},
		{`["a","ichnos-fake-path\u0026value/x"]`, withheldValue, true},
		{`["https://user:pass@h.example/"]`, `["https://***@h.example/"]`, true},
		{`["ichnos-fake-path","value"]`, withheldValue, true},
		{`["ichnos-fake-path", "spaced"]`, withheldValue, true},
		{`["ichnos-fake-sec\\","ret"]`, withheldValue, true},
		{`["ichnos-fake-quo\"","ret"]`, withheldValue, true},
		{`["ab\\","cd\\","ef"]`, withheldValue, true},
		{`["a"`, withheldValue, true},
		{`[1]`, withheldValue, true},
		{`"a"`, withheldValue, true},
	} {
		var withheld bool
		if got := s.stringList(tt.in, &withheld); got != tt.want || withheld != tt.withheld {
			t.Errorf("stringList(%s) = %s, %v, want %s, %v", tt.in, got, withheld, tt.want, tt.withheld)
		}
	}
}

// TestRedactContextDirs checks that a build context directory that
// redaction changes is marked as withheld.
func TestRedactContextDirs(t *testing.T) {
	const planted = "ichnos-fake-dir-value"
	got := mustRedact(t, &Record{&recordData{attrs: map[string]string{
		"build-arg:API_TOKEN":     planted,
		"vcs:localdir:assets":     "assets",
		"vcs:localdir:context":    "app/" + planted,
		"vcs:localdir:" + planted: "x",
	}}})
	want := []contextDir{{name: "assets", dir: "assets"}, {name: "context", dir: "app/***", withheld: true}, {name: "***", withheld: true}}
	if !slices.Equal(got.contextDirs, want) {
		t.Errorf("contextDirs = %+v, want %+v", got.contextDirs, want)
	}
}

func TestRedactCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := mustCollect(t, fixturePath(t, "control", "pr"))
	if _, err := redact(ctx, rec); !errors.Is(err, context.Canceled) {
		t.Errorf("redact() error = %v, want context.Canceled", err)
	}
	if _, err := redact(ctx, &Record{&recordData{attrs: rec.attrs, vertices: rec.vertices}}); err != nil {
		t.Errorf("redact() of a record with no steps error = %v, want nil", err)
	}
}

func TestRedactIsPure(t *testing.T) {
	path := fixturePath(t, "control", "pr")
	rec, err := NewBundleCollector().Collect(t.Context(), Source{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	rec.attrs["build-arg:API_TOKEN"] = "ichnos-fake-pure"
	before := dumpRecord(rec)
	once := mustRedact(t, rec)
	if after := dumpRecord(rec); after != before {
		t.Fatalf("redact() changed the Record")
	}
	if twice := mustRedact(t, rec); !redactedEqual(once, twice) {
		t.Errorf("redact() twice gave different results")
	}
	for i := range rec.builds[0].steps {
		clear(rec.builds[0].steps[i].op)
		for k := range rec.builds[0].steps[i].inputs {
			rec.builds[0].steps[i].inputs[k].step = 99
		}
	}
	if !redactedEqual(once, mustRedact(t, mustCollect(t, path))) {
		t.Errorf("changing the Record after redact() changed the redacted value")
	}
	checkNoPointers(t, reflect.ValueOf(once), "redacted")
}

func mustCollect(tb testing.TB, path string) *Record {
	tb.Helper()
	rec, err := NewBundleCollector().Collect(tb.Context(), Source{Path: path})
	if err != nil {
		tb.Fatal(err)
	}
	rec.attrs["build-arg:API_TOKEN"] = "ichnos-fake-pure"
	return rec
}

func checkNoPointers(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	k := v.Kind()
	if k == reflect.Pointer || k == reflect.UnsafePointer || k == reflect.Chan || k == reflect.Func {
		t.Errorf("%s is a %s", path, k)
	}
	if k == reflect.Interface && !v.IsNil() {
		checkNoPointers(t, v.Elem(), path)
	}
	if k == reflect.Struct {
		for i := range v.NumField() {
			checkNoPointers(t, v.Field(i), path+"."+v.Type().Field(i).Name)
		}
	}
	if k == reflect.Slice || k == reflect.Array {
		for i := range v.Len() {
			checkNoPointers(t, v.Index(i), fmt.Sprintf("%s[%d]", path, i))
		}
	}
	if k == reflect.Map {
		for _, key := range v.MapKeys() {
			checkNoPointers(t, v.MapIndex(key), fmt.Sprintf("%s[%v]", path, key))
		}
	}
}

func TestRedactFixtures(t *testing.T) {
	signed := false
	for _, path := range fixturePaths(t) {
		rec := func() *Record {
			r, err := NewBundleCollector().Collect(t.Context(), Source{Path: path})
			if err != nil {
				t.Fatalf("Collect(%s) error = %v", path, err)
			}
			return r
		}()
		got := mustRedact(t, rec)
		b := loadBundle(t, path)
		if strings.Contains(string(b.blob(b.layerHex("application/vnd.buildkit.otlp.json.v0"))), "Signature=") {
			signed = true
		}
		if strings.Contains(dumpRedacted(got), "Signature=") {
			t.Errorf("%s: redacted value holds a signed URL", path)
		}
		stepVertices := map[int]bool{}
		for _, b := range rec.builds {
			for _, s := range b.steps {
				stepVertices[s.vertex] = true
			}
		}
		for i, v := range got.vertices {
			if v.kind == kindStep && !stepVertices[i] {
				t.Errorf("%s: vertex %q is a build step, but no step points to it", path, rec.vertices[i].digest)
			}
		}
		for i, rb := range rec.builds {
			gb := got.builds[i]
			if gb.platform != rb.platform || len(gb.steps) != len(rb.steps) {
				t.Fatalf("%s: build %d changed", path, i)
			}
			for j, rs := range rb.steps {
				gs := gb.steps[j]
				if gs.withheld || gs.text != rs.text || gs.lines != rs.lines || gs.vertex != rs.vertex ||
					!slices.Equal(gs.inputs, rs.inputs) || !bytes.Equal(gs.op, rs.op) {
					t.Errorf("%s: redact() changed step %q of a clean record", path, rs.id)
				}
			}
		}
		for _, a := range got.buildArgs {
			if a.withheld || a.value != rec.attrs["build-arg:"+a.name] {
				t.Errorf("%s: redact() changed build argument %q of a clean record", path, a.name)
			}
		}
	}
	if !signed {
		t.Error("no fixture trace holds Signature=, so this test checks nothing")
	}
}

func FuzzRedactText(f *testing.F) {
	f.Add("RUN echo ", "API_TOKEN", "fake-value-1234", " && make")
	f.Add("ENV A=b \\\n  ", "apiKey", "v", "")
	f.Add("ENV ", "TOKEN", "x", " y")
	f.Add("https://u:p@h/?", "token", "q", "#f")
	f.Add("", "Authorization", "Bearer", "")
	f.Add("", "TOKEN", "pa/s?s#s", "")
	f.Add("", "TOKEN", "12/34", "")
	f.Add("", "TOKEN", "//", "")
	f.Add("0", "0", "//0", "")
	f.Add("-u0\" ", "Auth", ":", "0")
	f.Add("-u\" ", "Auth", "0", ":\"")
	f.Add("", "TOKEN", "pa'ss", "")
	f.Add("", "TOKEN", "p@ss/word", "")
	f.Add("", "TOKEN", "1234/x", "")
	f.Add("", "TOKEN", "/DEF+ghi", "")
	f.Add("RUN curl -H ", "Authorization", "Bearer", "")
	f.Add("  ", "password", "hunter2", "\nuser: app")
	f.Add("://0://0://", "@", "0", "0")
	f.Add("-u:\\ ", "Auth", "0", "1")
	f.Add("-u: ", "Auth", "=", "0")
	f.Add("RUN f(", "password", "hunter2", ")")
	f.Add("", "GPG_KEY", strings.Repeat("A1", 20), "")
	f.Add("RUN x \"{\\\"password\\\":\\\"", "KEYPASS", "a b", "\\\"}\"")
	f.Add("curl -fsSLu ci:abcd --user=ci:abcd ", "DB_PW", "`\nx", "")
	f.Add(" ", "Auth", ">", " ")
	f.Add("'password' => 'a b', user[password]=x ", "OTP", ">", " x")
	f.Add("date -u +%H:%M $(id -u):$(id -g) gpg --recv-keys ", "OAUTH", "x", "")
	f.Add("", "TOKEN", "curl", "")
	f.Add("", "TOKEN", "--user", "")
	f.Add("", "password", " => ", "")
	f.Fuzz(func(t *testing.T, prefix, name, value, suffix string) {
		text := prefix + name + "=" + value + suffix
		var withheld bool
		once := scrubber{}.text(text, &withheld)
		var again bool
		if twice := (scrubber{}).text(once, &again); twice != once {
			t.Fatalf("text(%q) = %q, then %q", text, once, twice)
		}
		checkURLPassword(t, prefix, value, suffix)
		checkLabeledValue(t, prefix, name, value, suffix)
		checkProxyPassword(t, value)
		checkQuotedOption(t, name, value)
		checkQuotedLabel(t, name, value)
		checkUserPassword(t, value)
		checkURLToken(t, value)
		checkKnownValue(t, prefix, value, suffix)
		if !isCredential(name, value) || value == "" || !validName(name) {
			return
		}
		if prefix != "" && isNameByte(prefix[len(prefix)-1]) {
			return
		}
		if suffix != "" && !strings.ContainsRune(" \t\r\n", rune(suffix[0])) {
			return
		}
		if strings.ContainsAny(value, " \t\r\n\"'\\*") || strings.Contains(prefix+name+"=", value) || strings.Contains(suffix, value) {
			return
		}
		if !withheld {
			t.Errorf("text(%q) did not report a withheld value", text)
		}
		if strings.Contains(once, value) {
			t.Errorf("text(%q) = %q, which holds the value %q", text, once, value)
		}
	})
}

// checkQuotedOption checks every way to quote an option and its value as two
// strings, in a list and in a command.
func checkQuotedOption(t *testing.T, name, value string) {
	t.Helper()
	option := "--" + name
	if whole, _ := credentialOption(option); !whole || strings.HasPrefix(value, "-") || strings.ContainsAny(value, " \t\r\n\"'\\*") || len(value) < 4 || strings.Contains(option, value) {
		return
	}
	for _, quote := range []string{`"`, `'`, `\"`, `\'`, `\\\"`} {
		for _, separator := range []string{",", ", ", " ", " \\\n", ",\n\t"} {
			text := "RUN x " + quote + option + quote + separator + quote + value + quote
			var withheld bool
			if got := (scrubber{}).text(text, &withheld); strings.Contains(got, value) || !withheld {
				t.Errorf("text(%q) = %q, %v, want no %q and true", text, got, withheld, value)
			}
		}
	}
}

// checkQuotedLabel checks every way to write a credential's name and value as
// two strings, in quotes that can be escaped, whatever separates them.
func checkQuotedLabel(t *testing.T, name, value string) {
	t.Helper()
	if !isCredentialName(name) || !validName(name) || len(value) < 4 || strings.ContainsAny(value, "\r\n\"'\\*") {
		return
	}
	for _, quote := range []string{`"`, `'`, `\"`, `\'`, `\\\"`} {
		for _, format := range []string{"{%[1]s%[2]s%[1]s", "x[%[1]s%[2]s%[1]s]"} {
			for _, separator := range []string{":", ": ", "=", " = ", "=>", " => "} {
				text := fmt.Sprintf(format, quote, name) + separator + quote + value + quote + " x"
				if strings.Count(text, value) != 1 {
					continue
				}
				var withheld bool
				if got := (scrubber{}).text(text, &withheld); strings.Contains(got, value) || !withheld {
					t.Errorf("text(%q) = %q, %v, want no %q and true", text, got, withheld, value)
				}
			}
		}
	}
}

func checkUserPassword(t *testing.T, password string) {
	t.Helper()
	if len(password) < 4 || strings.ContainsAny(password, " \t\r\n\"'\\*") {
		return
	}
	for _, option := range []string{"-u ", "-u", "-fsSLu ", "-4U ", "--user ", "--user=", "--proxy-user="} {
		text := "curl " + option + urlUser + ":" + password + " x"
		if strings.Count(text, password) != 1 {
			continue
		}
		var withheld bool
		if got := (scrubber{}).text(text, &withheld); strings.Contains(got, password) || !withheld {
			t.Errorf("text(%q) = %q, %v, want no %q and true", text, got, withheld, password)
		}
	}
}

func FuzzRedactOp(f *testing.F) {
	for _, path := range fixturePaths(f) {
		for _, b := range mustCollect(f, path).builds {
			for _, st := range b.steps {
				if st.op != nil {
					f.Add([]byte(st.op), "ichnos-fake-fuzz")
				}
			}
		}
	}
	f.Add([]byte(`{"env":["API_TOKEN=abcdefgh","A=abcdefgh"],"mkfile":{"data":"YWJjZGVmZ2g="},"build":{"def":"x"},"http_proxy":"u:p@h","u":"https://u:p@h/?a=1#f","n":1e999,"abcdefgh":1}`), "abcdefgh")
	f.Add([]byte(`{ "x" : 1 ,  "abcdefgh" : { "a" : [ 1 ] } , "k" :"v" }`), "abcdefgh")
	f.Add([]byte(`{"abcdefgh":1 , "token" :  2}`), "abcdefgh")
	f.Add([]byte(`{"env":["AUTH_ENABLED=True"],"args":["--strict-ssl=True"]}`), "True")
	f.Add([]byte(`{"u":"https://h/?000=1="}`), "00=1")
	f.Add([]byte(`{"":"://0://0://@"}`), "0")
	f.Add([]byte(`{"Op":{"source":{"identifier":"local://context","attrs":{"local.excludepatterns":"[\"abcd\\u0026efgh\"]"}}}}`), "abcd&efgh")
	f.Add([]byte(`{"args":["curl","-su","ci:a b","--user=ci:x","{\"password\":\"a b\"}","x[\"password\"] = 'a b'"]}`), "a b\"")
	f.Fuzz(func(t *testing.T, raw []byte, known string) {
		if !jsontext.Value(raw).IsValid(jsontext.AllowDuplicateNames(true)) {
			return
		}
		op, err := stepDefinition(raw)
		if err != nil || op == nil || len(known) > maxKnownBytes {
			return
		}
		redactOne := func(op jsontext.Value) redactedStep {
			rec := &Record{&recordData{
				attrs:  map[string]string{"build-arg:API_TOKEN": known},
				builds: []build{{steps: []step{{op: op}}}},
			}}
			got, err := redact(t.Context(), rec)
			if err != nil {
				t.Fatalf("redact() of the valid definition %q error = %v", op, err)
			}
			return got.builds[0].steps[0]
		}
		once := redactOne(op)
		if once.op.Kind() != '{' || !once.op.IsValid(jsontext.AllowDuplicateNames(true)) {
			t.Fatalf("redact() of %q gave invalid JSON %q", op, once.op)
		}
		if !once.withheld && !bytes.Equal(once.op, op) {
			t.Fatalf("redact() changed %q to %q without withholding anything", op, once.op)
		}
		if strings.Contains(known, "*") {
			return
		}
		if twice := redactOne(once.op); !bytes.Equal(twice.op, once.op) {
			t.Fatalf("redact() of %q gave %q, then %q", op, once.op, twice.op)
		}
		tree := opTree(t, once.op)
		if facts, err := newHasher(defaultSnapshotLimits()).readOp(once.op, once.changedEnv); err == nil {
			checkChangedEnvWithheld(t, opTree(t, op), tree, facts.env)
		}
		if scrubbable(known) {
			for _, s := range slices.Concat(treeStrings(tree), pathListElements(tree), heredocData(t, tree)) {
				if strings.Contains(s, known) {
					t.Fatalf("redact() of %q kept the known value %q: %q", op, known, once.op)
				}
				for i := 0; i+fragmentBytes <= len(known); i++ {
					if strings.Contains(s, known[i:i+fragmentBytes]) {
						t.Fatalf("redact() of %q kept %q of the known value %q: %q", op, known[i:i+fragmentBytes], known, once.op)
					}
				}
			}
		}
		checkCredentialMembers(t, tree)
	})
}

// envEntries returns Op.exec.meta.env of a decoded step definition.
func envEntries(op any) []any {
	for _, k := range []string{"Op", "exec", "meta", "env"} {
		m, _ := op.(map[string]any)
		op = m[k]
	}
	entries, _ := op.([]any)
	return entries
}

// checkChangedEnvWithheld checks that every entry of Op.exec.meta.env that
// redaction changed, between the decoded definitions before and after,
// withholds its variable in env, the snapshot's view of after.
func checkChangedEnvWithheld(tb testing.TB, before, after any, env []snapshot.EnvVar) {
	tb.Helper()
	b, a := envEntries(before), envEntries(after)
	if len(b) != len(a) {
		return
	}
	for i := range a {
		entry, ok := a[i].(string)
		if !ok || a[i] == b[i] {
			continue
		}
		name, _, _ := strings.Cut(entry, "=")
		k := slices.IndexFunc(env, func(e snapshot.EnvVar) bool { return e.Name == name })
		if k < 0 || !env[k].Withheld {
			tb.Fatalf("redaction changed the entry %q of Op.exec.meta.env, but the snapshot keeps its variable: %+v", entry, env)
		}
	}
}

// heredocData returns the decoded data of every file that a definition
// writes, which treeStrings sees only as base64.
func heredocData(tb testing.TB, v any) []string {
	tb.Helper()
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if mkfile, ok := child.(map[string]any); ok && k == "mkfile" {
				if data, ok := mkfile["data"].(string); ok {
					decoded, err := base64.StdEncoding.DecodeString(data)
					if err != nil && data != withheldValue {
						tb.Fatalf("redact() left file data that is not base64: %q", data)
					}
					out = append(out, string(decoded))
				}
			}
			out = append(out, heredocData(tb, child)...)
		}
	case []any:
		for _, child := range x {
			out = append(out, heredocData(tb, child)...)
		}
	}
	return out
}

// pathListElements returns the elements of every path list in the
// attributes of a decoded definition, a JSON list in a string, which
// treeStrings sees only encoded.
func pathListElements(v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if attrs, ok := child.(map[string]any); ok && k == "attrs" {
				for name, value := range attrs {
					var list []string
					if s, ok := value.(string); ok && isPathListAttr(name) && json.Unmarshal([]byte(s), &list) == nil {
						out = append(out, list...)
						out = append(out, strings.Join(list, `","`))
					}
				}
			}
			out = append(out, pathListElements(child)...)
		}
	case []any:
		for _, child := range x {
			out = append(out, pathListElements(child)...)
		}
	}
	return out
}

// treeStrings returns every name and string in a decoded definition.
func treeStrings(v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			out = append(out, k)
			out = append(out, treeStrings(child)...)
		}
	case []any:
		for _, child := range x {
			out = append(out, treeStrings(child)...)
		}
	case string:
		out = append(out, x)
	}
	return out
}

// checkCredentialMembers checks that every member whose name looks like a
// credential, and every such environment entry, has its value withheld.
func checkCredentialMembers(t *testing.T, v any) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if isCredentialName(k) && child != withheldValue {
				t.Fatalf("member %q kept its value %v", k, child)
			}
			if entries, ok := child.([]any); ok && k == "env" {
				for _, e := range entries {
					entry, _ := e.(string)
					if name, value, ok := strings.Cut(entry, "="); ok && isCredential(name, value) && value != "" && value != withheldValue {
						t.Fatalf("environment entry %q kept its value", entry)
					}
				}
			}
			checkCredentialMembers(t, child)
		}
	case []any:
		for _, child := range x {
			checkCredentialMembers(t, child)
		}
	}
}

// urlUser is the user name next to the passwords that the fuzz tests
// plant. A user name that survives shows that part of the user information
// did.
const urlUser = "ichnos-user"

// checkURLPassword checks that the user information of a URL never
// survives, whatever its password holds, with a plain user name or an
// email address as one.
func checkURLPassword(t *testing.T, prefix, password, suffix string) {
	t.Helper()
	const after = "@host.example/"
	if password == "" || strings.ContainsAny(password, "*") || strings.IndexFunc(password, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 ||
		strings.Contains(after+suffix, password) || strings.Contains(prefix+password+suffix, urlUser) {
		return
	}
	for _, before := range []string{"https://" + urlUser + ":", "https://" + urlUser + "@example.com:"} {
		if strings.Contains(prefix+before, password) {
			continue
		}
		text := prefix + before + password + after + suffix
		var withheld bool
		if got := (scrubber{}).text(text, &withheld); strings.Contains(got, password) || strings.Contains(got, urlUser) || !withheld {
			t.Errorf("text(%q) = %q, %v, which keeps the user information", text, got, withheld)
		}
	}
}

// checkLabeledValue checks that the value of a credential never survives
// when a colon, a spaced equals sign or an option labels it, as in a
// header, YAML, INI or a command line.
func checkLabeledValue(t *testing.T, prefix, name, value, suffix string) {
	t.Helper()
	if !isCredentialName(name) || !validName(name) || value == "" || value[0] == '-' ||
		strings.ContainsAny(value, "\"'\\*") || strings.IndexFunc(value, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 ||
		prefix != "" && !strings.ContainsRune(" \t\r\n", rune(prefix[len(prefix)-1])) || strings.Contains(prefix+name+suffix, value) {
		return
	}
	for _, text := range []string{
		prefix + name + ": " + value + "\n" + suffix,
		prefix + name + " = " + value + "\n" + suffix,
		prefix + `"` + name + `: ` + value + `"` + suffix,
		prefix + "--" + name + " " + value + " " + suffix,
	} {
		if strings.Count(text, value) != 1 {
			continue
		}
		var withheld bool
		if got := (scrubber{}).text(text, &withheld); strings.Contains(got, value) || !withheld {
			t.Errorf("text(%q) = %q, %v, which keeps the value %q", text, got, withheld, value)
		}
	}
}

// urlToken starts the tokens that checkURLToken plants as a user name.
const urlToken = "ichnos-token"

// checkURLToken checks that a token used alone as a URL's user name never
// survives. It may hold anything that a token of a known format can, which
// is never an @ or a colon, unless what comes before its first /, ?, #,
// quote or angle bracket reads as a host name with a dot, as in
// https://a.b/c@host, which every URL parser reads as a URL to a.b.
func checkURLToken(t *testing.T, token string) {
	t.Helper()
	token = urlToken + token
	if strings.ContainsAny(token, "*@:") || strings.IndexFunc(token, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 ||
		strings.Count(token, urlToken) != 1 {
		return
	}
	if i := strings.IndexAny(token, "/?#\"'<>`"); i >= 0 && keepsPath(token[:i]) {
		return
	}
	text := "https://" + token + "@host.example/"
	var withheld bool
	if got := (scrubber{}).str(text, &withheld); strings.Contains(got, urlToken) || !withheld {
		t.Errorf("str(%q) = %q, %v, which keeps the token", text, got, withheld)
	}
}

// checkProxyPassword checks that the user information of a proxy setting
// never survives, with or without a scheme, whatever its password holds.
func checkProxyPassword(t *testing.T, password string) {
	t.Helper()
	if password == "" || strings.Contains(password, "*") || strings.Contains(password, urlUser) {
		return
	}
	for _, setting := range []string{urlUser + ":" + password + "@proxy.example:3128", "http://" + urlUser + ":" + password + "@proxy.example:3128/"} {
		for _, tt := range []struct {
			redact func(scrubber, string, *bool) string
			text   string
		}{
			{scrubber.proxy, setting},
			{scrubber.envEntry, "HTTPS_PROXY=" + setting},
		} {
			if strings.Count(tt.text, password) != 1 {
				continue
			}
			var withheld bool
			if got := tt.redact(scrubber{}, tt.text, &withheld); strings.Contains(got, password) || strings.Contains(got, urlUser) || !withheld {
				t.Errorf("redact(%q) = %q, %v, which keeps the user information", tt.text, got, withheld)
			}
		}
	}
}

// checkKnownValue checks that the value of a credential build argument
// never survives in other text.
func checkKnownValue(t *testing.T, prefix, value, suffix string) {
	t.Helper()
	if !scrubbable(value) || len(value) > maxKnownBytes || strings.Contains(value, "*") {
		return
	}
	s, err := newScrubber(&Record{&recordData{attrs: map[string]string{"build-arg:API_TOKEN": value}}})
	if err != nil {
		t.Fatalf("newScrubber() error = %v", err)
	}
	text := prefix + value + suffix
	var withheld bool
	if got := s.text(text, &withheld); strings.Contains(got, value) || !withheld {
		t.Errorf("text(%q) = %q, %v, which keeps the known value %q", text, got, withheld, value)
	}
}

func validName(name string) bool {
	for i := range len(name) {
		if !isNameByte(name[i]) {
			return false
		}
	}
	return name != ""
}

// BenchmarkRedact redacts the lab records; a record of 1,000 steps that each
// use a credential in a URL, an assignment and environment variables; and
// strings of nearly maxStringBytes with a known value every 5 bytes, which
// cost the most per byte.
func BenchmarkRedact(b *testing.B) {
	b.Run("lab records", func(b *testing.B) {
		var records []*Record
		for _, p := range fixturePaths(b) {
			records = append(records, mustCollect(b, p))
		}
		benchmarkRedact(b, records...)
	})
	b.Run("known values", func(b *testing.B) {
		const planted = "ichnos-fake-value-1234"
		ops := make([]map[string]any, 1000)
		for i := range ops {
			cmd := fmt.Sprintf("curl -fsSL https://ci:%s@registry.example/v2/%d?sig=%s -o /tmp/x && API_TOKEN=%s make", planted, i, planted, planted)
			ops[i] = map[string]any{"Op": map[string]any{"exec": map[string]any{"meta": map[string]any{
				"args": []any{"/bin/sh", "-c", cmd},
				"env":  []any{"PATH=/usr/local/bin:/usr/bin", "API_TOKEN=" + planted, "HTTP_PROXY=http://ci:" + planted + "@proxy.example:3128"},
			}}}}
		}
		rec := recordWith(b, map[string]string{"build-arg:API_TOKEN": planted}, ops...)
		for i := range rec.builds[0].steps {
			rec.builds[0].steps[i].text = "RUN " + fmt.Sprint(ops[i]["Op"])
		}
		benchmarkRedact(b, rec)
	})
	b.Run("crafted strings", func(b *testing.B) {
		n := maxStringBytes/5 - 16
		rec := recordWith(b, map[string]string{"build-arg:API_TOKEN": "abcd"},
			map[string]any{"args": []any{strings.Repeat("abcdX", n) + " TOKEN=y", "TOKEN=" + strings.Repeat("abcdX", n)}})
		benchmarkRedact(b, rec)
	})
}

func benchmarkRedact(b *testing.B, records ...*Record) {
	b.Helper()
	b.ReportAllocs()
	for b.Loop() {
		for _, r := range records {
			if _, err := redact(b.Context(), r); err != nil {
				b.Fatal(err)
			}
		}
	}
}
