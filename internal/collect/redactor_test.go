package collect

import "testing"

func TestRedactor(t *testing.T) {
	recordWith := func(value string) *Record {
		return &Record{&recordData{attrs: map[string]string{"build-arg:API_TOKEN": value}}}
	}
	base, pr := recordWith("ichnos-fake-one"), recordWith("ichnos-fake-two")
	r, err := NewRedactor(base, pr)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"src/main.go":                     "src/main.go",
		"a/ichnos-fake-one/b":             "a/***/b",
		"ichnos-fake-two.txt":             "***.txt",
		"ichnos-fake-one ichnos-fake-two": "*** ***",
		"a/password=hunter2/b":            "a/password=***",
		"caf\xe9":                         "caf\ufffd",
	} {
		if got := r.Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
	// The replacement of invalid UTF-8 can complete a credential.
	if r, err = NewRedactor(recordWith("ab\ufffdcdefgh")); err != nil {
		t.Fatal(err)
	}
	if got := r.Text("x/ab\xffcdefgh"); got != "x/***" {
		t.Errorf("Text() of a credential with invalid UTF-8 = %q, want it redacted", got)
	}
}
