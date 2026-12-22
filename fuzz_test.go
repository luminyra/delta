package delta

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"regexp"
	"slices"
	"testing"
)

// hugeExponent matches numbers the reference would expand into many digits.
var hugeExponent = regexp.MustCompile(`[eE][+-]?0*[1-9]\d{3}`)

// skipHuge skips input that only the reference cannot handle.
func skipHuge(t *testing.T, inputs ...string) {
	for _, in := range inputs {
		if len(in) > 4096 || hugeExponent.MatchString(in) {
			t.Skip()
		}
	}
}

// parses reports whether parse accepts data, and checks that it agrees with
// encoding/json/jsontext on what is JSON.
func parses(t *testing.T, data string) bool {
	_, err := parse([]byte(data), limitsOf(nil), ErrDocument)
	if err != nil && !errors.Is(err, ErrLimit) && jsontext.Value(data).IsValid() {
		t.Fatalf("parse(%q): %v", data, err)
	}
	if err == nil && !jsontext.Value(data).IsValid() {
		t.Fatalf("parse accepts %q", data)
	}
	return err == nil
}

// FuzzApply applies any patch to any document and compares the outcome with
// the reference.
func FuzzApply(f *testing.F) {
	f.Add(`{"a":[1,2,{"b":null}]}`, `[{"op":"copy","from":"/a","path":"/b"},{"op":"replace","path":"/b/2/b","value":1.0},{"op":"test","path":"/a/2","value":{"b":null}}]`)
	f.Add(`[1,2,3]`, `[{"op":"move","from":"/0","path":"/-"},{"op":"remove","path":"/1"},{"op":"add","path":"","value":{}}]`)
	f.Add(`{"":{"~/":1}}`, `[{"op":"copy","from":"","path":"//~0~1"},{"op":"move","from":"/","path":"/x"}]`)
	f.Fuzz(func(t *testing.T, doc, patch string) {
		skipHuge(t, doc, patch)
		p, err := ParsePatch([]byte(patch))
		if err != nil {
			if !errors.Is(err, ErrPatch) && !errors.Is(err, ErrLimit) {
				t.Fatal(err)
			}
			return
		}
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := ParsePatch(data); err != nil || !slices.EqualFunc(p, again, func(a, b Operation) bool {
			return a.Op == b.Op && a.Path == b.Path && a.From == b.From && string(a.Value) == string(b.Value)
		}) {
			t.Fatalf("%s: %v, %v", data, again, err)
		}
		if !parses(t, doc) {
			return
		}
		if _, err := p.Apply([]byte(doc)); errors.Is(err, ErrLimit) {
			return
		}
		checkApply(t, doc, p)
	})
}

// FuzzCreate checks apply(a, create(a, b)) == b and ApplyMerge against the
// reference.
func FuzzCreate(f *testing.F) {
	f.Add(`{"a":[1,2,3],"b":{"c":1}}`, `{"a":[2,3,4],"b":{"c":null}}`)
	f.Add(`[[],[1],{"x":"\u00e9"}]`, `[[1],{"x":"é"},[],1e2]`)
	f.Add(`"a"`, `{"a/b":{"~":0}}`)
	f.Fuzz(func(t *testing.T, a, b string) {
		skipHuge(t, a, b)
		if !parses(t, a) || !parses(t, b) {
			return
		}
		checkCreate(t, a, b)
		checkMerge(t, a, b)
	})
}

// FuzzMerge merges any patch into a struct. What changed must be allowed, and
// a failure must change nothing.
func FuzzMerge(f *testing.F) {
	allow := Paths{"/name", "/address/city", "/meta/a", "/raw/k/x", "/members/bob/size", "/ports", "/id", "/point/x"}
	f.Add(`{"name":"x","address":{"city":"y"},"meta":{"a":[1]},"members":{"bob":{"size":3}},"ports":{"1":"a","80":null}}`)
	f.Add(`{"raw":{"k":{"x":1}},"id":null}`)
	f.Add(`{"point":{"x":3},"address":null}`)
	f.Add(`{"meta":{"b":1}}`)
	f.Fuzz(func(t *testing.T, patch string) {
		for _, start := range []profile{{}, newProfile()} {
			p, text := start, dump(t, start)
			err := Merge(&p, []byte(patch), allow)
			if dump(t, start) != text {
				t.Fatalf("%s changed a shallow copy", patch)
			}
			if err != nil {
				if e, ok := errors.AsType[*Error](err); !ok || e.Op != -1 {
					t.Fatalf("%s: %#v", patch, err)
				}
				if dump(t, p) != text {
					t.Fatalf("%s: a failed Merge changed the struct", patch)
				}
				continue
			}
			list, err := Summarize(start, p)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range list {
				// A container on the way to an allowed path may be created.
				created := (c.Before == nil || string(c.Before) == "null") &&
					slices.ContainsFunc(allow, func(a jsontext.Pointer) bool { return c.Path.Contains(a) })
				if !allow.Cover(c.Path) && !created {
					t.Fatalf("%s changed %s from %s to %s", patch, c.Path, c.Before, c.After)
				}
			}
		}
	})
}
