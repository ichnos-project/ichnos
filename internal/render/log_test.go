package render

import "testing"

func TestLogLine(t *testing.T) {
	for in, want := range map[string]string{
		"reading a.dockerbuild: %s": "reading a.dockerbuild: %s",
		"a\x1b[31m\nb\u202ec":       "a\ufffd[31m\ufffdb\ufffdc",
		"a\u3164b\u2800c\ufe0fd":    "a\ufffdb\ufffdc\ufffdd",
		"\xff":                      "\ufffd",
		"##[error]a":                "# #[error]a",
		"###vso[task]a":             "# # #vso[task]a",
	} {
		if got := LogLine(in); got != want {
			t.Errorf("LogLine(%q) = %q, want %q", in, got, want)
		}
	}
}
