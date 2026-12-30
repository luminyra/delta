package delta

import (
	"encoding/json/jsontext"
	"math/rand/v2"
	"testing"
)

// The test cases of RFC 7396, appendix A.
var rfc7396 = []struct{ doc, patch, want string }{
	{`{"a":"b"}`, `{"a":"c"}`, `{"a":"c"}`},
	{`{"a":"b"}`, `{"b":"c"}`, `{"a":"b","b":"c"}`},
	{`{"a":"b"}`, `{"a":null}`, `{}`},
	{`{"a":"b","b":"c"}`, `{"a":null}`, `{"b":"c"}`},
	{`{"a":["b"]}`, `{"a":"c"}`, `{"a":"c"}`},
	{`{"a":"c"}`, `{"a":["b"]}`, `{"a":["b"]}`},
	{`{"a":{"b":"c"}}`, `{"a":{"b":"d","c":null}}`, `{"a":{"b":"d"}}`},
	{`{"a":[{"b":"c"}]}`, `{"a":[1]}`, `{"a":[1]}`},
	{`["a","b"]`, `["c","d"]`, `["c","d"]`},
	{`{"a":"b"}`, `["c"]`, `["c"]`},
	{`{"a":"foo"}`, `null`, `null`},
	{`{"a":"foo"}`, `"bar"`, `"bar"`},
	{`{"e":null}`, `{"a":1}`, `{"e":null,"a":1}`},
	{`[1,2]`, `{"a":"b","c":null}`, `{"a":"b"}`},
	{`{}`, `{"a":{"bb":{"ccc":null}}}`, `{"a":{"bb":{}}}`},
}

func TestApplyMerge(t *testing.T) {
	tests := append(rfc7396, []struct{ doc, patch, want string }{
		// The example of section 3.
		{`{"title":"Goodbye!","author":{"givenName":"John","familyName":"Doe"},"tags":["example","sample"],"content":"This will be unchanged"}`,
			`{"title":"Hello!","phoneNumber":"+01-123-456-7890","author":{"familyName":null},"tags":["example"]}`,
			`{"title":"Hello!","author":{"givenName":"John"},"tags":["example"],"content":"This will be unchanged","phoneNumber":"+01-123-456-7890"}`},
		{`{"n":1}`, `{"n":9007199254740993}`, `{"n":9007199254740993}`},
		{`{"a":1}`, `{"a":[{"b":null}]}`, `{"a":[{"b":null}]}`},
	}...)
	for _, tt := range tests {
		got, err := ApplyMerge([]byte(tt.doc), []byte(tt.patch))
		if err != nil || string(got) != tt.want {
			t.Errorf("ApplyMerge(%s, %s) = %s, %v, want %s", tt.doc, tt.patch, got, err, tt.want)
		}
	}
	_, err := ApplyMerge([]byte(`{`), []byte(`{}`))
	wantError(t, err, ErrDocument, -1, "")
	_, err = ApplyMerge([]byte(`{}`), []byte(`{"a":{"b":1,"b":2}}`))
	wantError(t, err, ErrPatch, -1, "/a/b")
}

func TestApplyMergeAgainstReference(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(9, 10))
	for range 30_000 {
		doc, patch := genJSON(r, 4), genJSON(r, 4)
		checkMerge(t, doc, patch)
	}
}

func checkMerge(t *testing.T, doc, patch string) {
	t.Helper()
	got, err := ApplyMerge([]byte(doc), []byte(patch))
	if err != nil {
		t.Fatalf("ApplyMerge(%s, %s): %v", doc, patch, err)
	}
	if want := refMerge(refParse(t, []byte(doc)), refParse(t, []byte(patch))); !refEqual(refParse(t, got), want) {
		t.Fatalf("ApplyMerge(%s, %s) = %s, want %v", doc, patch, got, want)
	}
}

func TestCreateMerge(t *testing.T) {
	for _, tt := range []struct{ from, to, want string }{
		{`{"a":1,"b":{"c":1,"d":2}}`, `{"b":{"c":1,"d":3,"e":[null]}}`, `{"a":null,"b":{"d":3,"e":[null]}}`},
		{`{"a":1}`, `{"a":1.0}`, `{}`},
		{`{"a":null}`, `{"a":null,"b":1}`, `{"b":1}`},
		{`{"a":{"b":1}}`, `{"a":{}}`, `{"a":{"b":null}}`},
		{`[1]`, `[1]`, `[1]`},
		{`{}`, `null`, `null`},
		{`[1]`, `{}`, `{}`},
	} {
		got, err := CreateMerge([]byte(tt.from), []byte(tt.to))
		if err != nil || string(got) != tt.want {
			t.Errorf("CreateMerge(%s, %s) = %s, %v, want %s", tt.from, tt.to, got, err, tt.want)
		}
	}
	for _, tt := range []struct {
		from, to string
		path     jsontext.Pointer
	}{
		{`{"a":1}`, `{"a":null}`, "/a"},
		{`{}`, `{"a":null}`, "/a"},
		{`{}`, `{"a":{"b":[],"c":{"d":null}}}`, "/a/c/d"},
		{`{"x":{"y":1}}`, `{"x":{"y":{"z":null}}}`, "/x/y/z"},
		{`[]`, `{"a":null}`, "/a"},
	} {
		_, err := CreateMerge([]byte(tt.from), []byte(tt.to))
		wantError(t, err, ErrNull, -1, tt.path)
	}
}

func TestPathsCover(t *testing.T) {
	paths := Paths{"/a", "/b/c"}
	for path, want := range map[jsontext.Pointer]bool{
		"/a": true, "/a/x": true, "/ab": false, "/A": false, "": false, "/b": false, "/b/c/d": true, "/b/cd": false,
	} {
		if got := paths.Cover(path); got != want {
			t.Errorf("Cover(%q) = %t", path, got)
		}
	}
	if (Paths{}).Cover("") || !(Paths{""}).Cover("/x") {
		t.Error("the empty list covers nothing, the empty path everything")
	}
}
