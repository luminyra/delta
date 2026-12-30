package delta

import (
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// wantError checks the kind, the operation and the path of an error.
func wantError(t *testing.T, err, kind error, op int, path jsontext.Pointer) {
	t.Helper()
	e, ok := errors.AsType[*Error](err)
	if !ok || !errors.Is(err, kind) || e.Op != op || e.Path != path {
		t.Fatalf("error = %#v (%v), want %v at operation %d, path %q", err, err, kind, op, path)
	}
}

func wantJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	if !refEqual(refParse(t, got), refParse(t, []byte(want))) {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func apply(doc, patch string, opts ...Option) ([]byte, error) {
	p, err := ParsePatch([]byte(patch), opts...)
	if err != nil {
		return nil, err
	}
	return p.Apply([]byte(doc), opts...)
}

func TestSuite(t *testing.T) {
	enable := map[string]string{ // records the suite disables, with the expected result
		"Toplevel scalar values OK?":       `"bar"`,
		"Whole document":                   `{"foo": 1}`,
		"duplicate ops":                    "",
		"A.13 Invalid JSON Patch Document": "",
	}
	ran := 0
	for _, name := range []string{"tests.json", "spec_tests.json"} {
		data, err := os.ReadFile("testdata/json-patch-tests/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var records []struct {
			Comment  string
			Doc      jsontext.Value
			Patch    jsontext.Value
			Expected jsontext.Value
			Error    string
			Disabled bool
		}
		opts := json.JoinOptions(json.MatchCaseInsensitiveNames(true), jsontext.AllowDuplicateNames(true))
		if err := json.Unmarshal(data, &records, opts); err != nil {
			t.Fatal(err)
		}
		for i, r := range records {
			t.Run(fmt.Sprintf("%s/%d", name, i), func(t *testing.T) {
				if r.Doc == nil {
					t.Skip("comment only")
				}
				want := string(r.Expected)
				if r.Disabled {
					var ok bool
					if want, ok = enable[r.Comment]; !ok {
						t.Fatalf("disabled record %q is not accounted for", r.Comment)
					}
				} else if (r.Expected == nil) == (r.Error == "") {
					t.Fatalf("record %q has no single expectation", r.Comment)
				}
				ran++
				got, err := apply(string(r.Doc), string(r.Patch))
				if want == "" {
					if err == nil {
						t.Fatalf("%s: got %s, want error %q", r.Comment, got, r.Error)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s: %v", r.Comment, err)
				}
				wantJSON(t, got, want)
			})
		}
	}
	if ran < 100 {
		t.Errorf("ran only %d records", ran)
	}
}

// The examples of RFC 6901, section 5.
func TestLookup(t *testing.T) {
	doc := `{"foo": ["bar", "baz"], "": 0, "a/b": 1, "c%d": 2, "e^f": 3, "g|h": 4, "i\\j": 5, "k\"l": 6, " ": 7, "m~n": 8}`
	for path, want := range map[jsontext.Pointer]string{
		"": doc, "/foo": `["bar","baz"]`, "/foo/0": `"bar"`, "/": "0", "/a~1b": "1", "/c%d": "2", "/e^f": "3",
		"/g|h": "4", `/i\j`: "5", `/k"l`: "6", "/ ": "7", "/m~0n": "8",
	} {
		got, err := Lookup([]byte(doc), path)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		wantJSON(t, got, want)
	}
	for _, path := range []jsontext.Pointer{
		"foo", "/~", "/~2", "/\xff", "/foo/-", "/foo/2", "/foo/00", "/foo/-1", "/foo/+1", "/foo/1e0",
		"/foo/", "/foo/99999999999999999999", "/foo/0/x", "/nope",
	} {
		_, err := Lookup([]byte(doc), path)
		wantError(t, err, ErrNotFound, -1, path)
	}
	_, err := Lookup([]byte(`{`), "")
	wantError(t, err, ErrDocument, -1, "")
}

func TestParsePatchStrict(t *testing.T) {
	for _, tt := range []struct {
		patch string
		op    int
		path  jsontext.Pointer
	}{
		{``, -1, ""},
		{`{}`, -1, ""},
		{`null`, -1, ""},
		{`[] []`, -1, ""},
		{`[}`, -1, "/0"},
		{`[1]`, 0, ""},
		{`[{"path":"/a"}]`, 0, ""},
		{`[{"op":1,"path":"/a"}]`, 0, ""},
		{`[{"op":"remove"}]`, 0, ""},
		{`[{"op":"remove","path":"/a"},{"op":"spam","path":"/a"}]`, 1, "/a"},
		{`[{"op":"Remove","path":"/a"}]`, 0, "/a"},
		{`[{"op":"remove","path":"a"}]`, 0, "a"},
		{`[{"op":"remove","path":"/~2"}]`, 0, "/~2"},
		{`[{"op":"remove","path":""}]`, 0, ""},
		{`[{"op":"add","path":"/a"}]`, 0, "/a"},
		{`[{"op":"remove","path":7}]`, 0, ""},
		{`[{"op":"move","path":"/a"}]`, 0, "/a"},
		{`[{"op":"move" "path":"/a"}]`, -1, "/0"},
		{`[{5:"move"}]`, -1, "/0"},
		{`[tru]`, -1, "/0"},
		{`[{"op":"copy","path":"/a","from":null}]`, 0, "/a"},
		{`[{"op":"copy","path":"/a","from":"b"}]`, 0, "/a"},
		{`[{"op":"move","from":"/a","path":"/a/b"}]`, 0, "/a/b"},
		{`[{"op":"move","from":"","path":"/a"}]`, 0, "/a"},
		{`[{"op":"add","path":"/a","value":1,"value":2}]`, -1, "/0/value"},
		{`[{"op":"add","path":"/a","value":{"x":1,"\u0078":2}}]`, -1, "/0/value/x"},
	} {
		_, err := ParsePatch([]byte(tt.patch))
		t.Run(tt.patch, func(t *testing.T) { wantError(t, err, ErrPatch, tt.op, tt.path) })
	}
	p, err := ParsePatch([]byte(`[{"op":"remove","path":"/a","from":7,"value":[],"x":1},
		{"op":"move","from":"/a","path":"/ab"},{"op":"test","path":"/a","value":null}]`))
	want := Patch{
		{Op: Remove, Path: "/a"}, {Op: Move, From: "/a", Path: "/ab"},
		{Op: Test, Path: "/a", Value: jsontext.Value("null")},
	}
	if err != nil || fmt.Sprint(p) != fmt.Sprint(want) {
		t.Fatalf("got %v, %v", p, err)
	}
}

func TestPatchJSON(t *testing.T) {
	const text = `[{"op":"add","path":"/a\"","value":{"b":null}},{"op":"remove","path":"/b"},{"op":"copy","from":"","path":"/c"}]`
	var p Patch
	if err := jsonv1.Unmarshal([]byte(text), &p); err != nil {
		t.Fatal(err)
	}
	got, err := jsonv1.Marshal(p)
	if err != nil || string(got) != text {
		t.Fatalf("got %s, %v", got, err)
	}
	if err := json.Unmarshal([]byte(`[{"op":"add"}]`), &p); !errors.Is(err, ErrPatch) || len(p) != 3 {
		t.Fatalf("err = %v, patch %v", err, p)
	}
	if got, err := json.Marshal(Patch(nil)); err != nil || string(got) != "[]" {
		t.Fatalf("got %s, %v", got, err)
	}
	for _, o := range []Operation{
		{}, {Op: Add, Path: "/a"}, {Op: Add, Path: "/a", Value: jsontext.Value("{")}, {Op: Remove, Path: "/\xff"},
	} {
		_, err := Patch{{Op: Remove, Path: "/x"}, o}.MarshalJSON()
		wantError(t, err, ErrPatch, 1, o.Path)
		_, err = Patch{{Op: Remove, Path: "/x"}, o}.Apply([]byte(`{"x":1}`))
		wantError(t, err, ErrPatch, 1, o.Path)
	}
}

func TestApply(t *testing.T) {
	for _, tt := range []struct{ doc, patch, want string }{
		// The text of numbers and the order of members survive.
		{`{ "z": 9007199254740993, "a": 1.50, "s": "\u0041\/" }`, `[{"op":"add","path":"/b","value":1E2}]`,
			`{"z":9007199254740993,"a":1.50,"s":"A/","b":1E2}`},
		{`{"a":1,"b":2,"c":3}`, `[{"op":"replace","path":"/a","value":4},{"op":"remove","path":"/b"},{"op":"add","path":"/b","value":5}]`,
			`{"a":4,"c":3,"b":5}`},
		{`{"a":1}`, `[{"op":"test","path":"/a","value":10e-1},{"op":"test","path":"","value":{"a":1.0}}]`, `{"a":1}`},
		{`{"a":[1,2,3]}`, `[{"op":"move","from":"/a/0","path":"/a/2"}]`, `{"a":[2,3,1]}`},
		{`{"a":{"b":1}}`, `[{"op":"move","from":"/a/b","path":""}]`, `1`},
		{`{"a":1}`, `[{"op":"copy","from":"","path":"/b"},{"op":"copy","from":"","path":"/b/c"}]`, `{"a":1,"b":{"a":1,"c":{"a":1,"b":{"a":1}}}}`},
		{`{"a":[[1]]}`, `[{"op":"copy","from":"/a","path":"/b"},{"op":"copy","from":"/b","path":"/c"},{"op":"add","path":"/b/0/-","value":2},{"op":"remove","path":"/a/0/0"}]`,
			`{"a":[[]],"b":[[1,2]],"c":[[1]]}`},
		{`{"a":1}`, `[{"op":"move","from":"/a","path":"/a"}]`, `{"a":1}`},
		// A value moved out of a copy is still in the original.
		{`{"a":{"x":{"y":1}}}`, `[{"op":"copy","from":"/a","path":"/b"},{"op":"move","from":"/b/x","path":"/c"},{"op":"replace","path":"/c/y","value":2}]`,
			`{"a":{"x":{"y":1}},"b":{},"c":{"y":2}}`},
	} {
		got, err := apply(tt.doc, tt.patch)
		if err != nil || string(got) != tt.want {
			t.Errorf("%s: got %s, %v, want %s", tt.patch, got, err, tt.want)
		}
	}
	for _, tt := range []struct {
		patch string
		kind  error
		path  jsontext.Pointer
	}{
		{`{"op":"test","path":"/n","value":9007199254740992}`, ErrTest, "/n"},
		{`{"op":"test","path":"/n","value":"9007199254740993"}`, ErrTest, "/n"},
		{`{"op":"test","path":"/x","value":null}`, ErrNotFound, "/x"},
		{`{"op":"move","from":"/x","path":"/y"}`, ErrNotFound, "/x"},
		{`{"op":"replace","path":"/x","value":1}`, ErrNotFound, "/x"},
		{`{"op":"replace","path":"/a/-","value":1}`, ErrNotFound, "/a/-"},
		{`{"op":"remove","path":"/a/1"}`, ErrNotFound, "/a/1"},
		{`{"op":"add","path":"/a/3","value":1}`, ErrNotFound, "/a/3"},
		{`{"op":"add","path":"/n/x","value":1}`, ErrNotFound, "/n/x"},
		{`{"op":"add","path":"/n/x/y","value":1}`, ErrNotFound, "/n/x/y"},
		{`{"op":"add","path":"/a/x/y","value":1}`, ErrNotFound, "/a/x/y"},
	} {
		doc := `{"n":9007199254740993,"a":[1]}`
		got, err := apply(doc, `[{"op":"add","path":"/a/0","value":0},{"op":"remove","path":"/a/0"},`+tt.patch+`]`)
		wantError(t, err, tt.kind, 2, tt.path)
		if got != nil {
			t.Errorf("%s: got %s with an error", tt.patch, got)
		}
	}
	_, err := Patch{}.Apply([]byte(`{"a":1,"a":2}`))
	wantError(t, err, ErrDocument, -1, "/a")
}

func TestLimits(t *testing.T) {
	deep := strings.Repeat("[", 6) + strings.Repeat("]", 6)
	five := strings.Repeat("[", 5) + strings.Repeat("]", 5)
	for name, err := range map[string]error{
		"document bytes": second(apply(`"123456789"`, `[]`, MaxBytes(10))),
		"patch bytes":    second(ParsePatch([]byte(`[         ]`), MaxBytes(10))),
		"document depth": second(apply(deep, `[]`, MaxDepth(5))),
		"value depth":    second(ParsePatch([]byte(`[{"op":"add","path":"/a","value":`+deep+`}]`), MaxDepth(5))),
		"value depth 2":  second(Patch{{Op: Add, Value: jsontext.Value(deep)}}.Apply([]byte("1"), MaxDepth(5))),
		"patch depth":    second(ParsePatch([]byte("["+five+","+strings.Repeat("[", 7)), MaxDepth(5))),
		"result depth":   second(apply(`{"a":[]}`, `[{"op":"add","path":"/a/0","value":`+five+`}]`, MaxDepth(5))),
		"operations":     second(ParsePatch([]byte(`[1,1,1]`), MaxOps(2))),
		"operations 2":   second(make(Patch, 3).Apply([]byte("1"), MaxOps(2))),
		"result bytes":   second(Patch{{Op: Copy, From: "/0", Path: "/1"}}.Apply([]byte(`["123456"]`), MaxBytes(12))),
		"growing bytes":  second(slices.Repeat(Patch{{Op: Copy, From: "/0", Path: "/1"}}, 9).Apply([]byte(`["123456"]`), MaxBytes(12))),
		"exponent":       second(apply(`[1e9999999999999999999]`, `[]`)),
		"merge document": second(ApplyMerge([]byte(`{   }`), []byte(`{}`), MaxBytes(4))),
		"merge patch":    second(ApplyMerge([]byte(`{}`), []byte(`{   }`), MaxBytes(4))),
		"merge result":   second(ApplyMerge([]byte(`{"a":1}`), []byte(`{"b":1}`), MaxBytes(8))),
		"create merge":   second(CreateMerge([]byte(`{"a":1,"b":2}`), []byte(`{"c":[1,2]}`), MaxBytes(14))),
		"create patch":   second(CreatePatch([]byte(`1`), []byte(`2`), MaxBytes(20))),
	} {
		if !errors.Is(err, ErrLimit) {
			t.Errorf("%s: error = %v, want ErrLimit", name, err)
		}
	}
	if _, err := apply(five, `[]`, MaxDepth(5)); err != nil {
		t.Error(err)
	}
	// On the way the document may take more than the result.
	twice := Patch{{Op: Copy, From: "/0", Path: "/1"}, {Op: Remove, Path: "/0"}}
	if got, err := twice.Apply([]byte(`["123456"]`), MaxBytes(12)); err != nil || string(got) != `["123456"]` {
		t.Errorf("got %s, %v", got, err)
	}
	// Zero values mean the defaults, and the depth has a ceiling.
	if l := limitsOf([]Option{MaxBytes(0), MaxDepth(-1), MaxOps(0)}); l != (limits{DefaultMaxBytes, DefaultMaxDepth, DefaultMaxOps}) {
		t.Errorf("limits = %+v", l)
	}
	if l := limitsOf([]Option{MaxDepth(1 << 30)}); l.depth != maxDepth {
		t.Errorf("depth = %d", l.depth)
	}
	deepest := strings.Repeat("[", maxDepth) + strings.Repeat("]", maxDepth)
	if p, err := CreatePatch([]byte("1"), []byte(deepest), MaxDepth(1<<30)); err != nil {
		t.Error(err)
	} else if data, err := p.MarshalJSON(); err != nil {
		t.Error(err)
	} else if _, err := ParsePatch(data, MaxDepth(1<<30)); err != nil {
		t.Error(err)
	}
}

func second[T any](_ T, err error) error { return err }

// A patch that doubles the document again and again must be stopped by its
// size, not by running out of memory.
func TestCopyBomb(t *testing.T) {
	var wide, nested Patch
	for i := range 1000 {
		wide = append(wide, Operation{Op: Copy, From: "", Path: jsontext.Pointer(fmt.Sprintf("/%d", i))})
		nested = append(nested, Operation{Op: Copy, From: "/a", Path: "/a/-"})
	}
	_, err := wide.Apply([]byte(`{"a":[1,2,3]}`), MaxDepth(maxDepth))
	if !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if e, _ := errors.AsType[*Error](err); e.Op > 25 {
		t.Errorf("stopped only at operation %d", e.Op)
	}
	if _, err = nested.Apply([]byte(`{"a":[1]}`)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

// Copying a large value over the same place does not grow the document, so
// only sharing keeps it cheap.
func TestCopyIsShared(t *testing.T) {
	t.Parallel()
	big := `{"a":[` + strings.Repeat("0,", 200_000) + `0]}`
	var p Patch
	for range 500 {
		p = append(p, Operation{Op: Copy, From: "/a", Path: "/b"}, Operation{Op: Replace, Path: "/b/7", Value: jsontext.Value("1")})
	}
	start := time.Now()
	got, err := p.Apply([]byte(big))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d operations on %d bytes took %v", len(p), len(big), time.Since(start))
	if v, err := Lookup(got, "/a/7"); err != nil || string(v) != "0" {
		t.Errorf("/a/7 = %s, %v", v, err)
	}
	if v, err := Lookup(got, "/b/7"); err != nil || string(v) != "1" {
		t.Errorf("/b/7 = %s, %v", v, err)
	}
}

func TestApplyAgainstReference(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	applied := 0
	for i := range 10_000 {
		text := genJSON(r, 4)
		if i%2 == 0 { // containers only, which copies share
			text = `{"a":{"b":{"c":[[]]}},"b":[[[]],{"a":{}}]}`
		}
		doc := refParse(t, []byte(text))
		p := genPatch(t, r, doc)
		if checkApply(t, text, p) {
			applied++
		}
	}
	if applied < 5000 {
		t.Errorf("only %d patches applied", applied)
	}
}

// checkApply compares Apply with the reference and reports success.
func checkApply(t *testing.T, doc string, p Patch) bool {
	t.Helper()
	input := []byte(doc)
	got, err := p.Apply(input)
	if string(input) != doc {
		t.Fatalf("Apply modified its input: %s", input)
	}
	want, refErr := refApply(t, refParse(t, input), p)
	if (err != nil) != (refErr != nil) {
		t.Fatalf("doc %s\npatch %v\nerr %v, reference %v", doc, p, err, refErr)
	}
	if err != nil {
		return false
	}
	if !refEqual(refParse(t, got), want) {
		t.Fatalf("doc %s\npatch %v\ngot %s", doc, p, got)
	}
	checkSizes(t, p, doc)
	return true
}

// checkSizes verifies the sizes and heights the editor tracks.
func checkSizes(t *testing.T, p Patch, doc string) {
	t.Helper()
	lim := limitsOf(nil)
	root, err := parse([]byte(doc), lim, ErrDocument)
	if err != nil {
		t.Fatal(err)
	}
	e := editor{root: root, lim: lim}
	for i := range p {
		if _, err := e.apply(&p[i]); err != nil {
			t.Fatal(err)
		}
		text := e.root.encode()
		fresh, err := parse(text, lim, ErrDocument)
		if err != nil {
			t.Fatal(err)
		}
		if e.root.size() != len(text) || e.root.height() != fresh.height() {
			t.Fatalf("doc %s\npatch %v\nsize %d, height %d of %s", doc, p[:i+1], e.root.size(), e.root.height(), text)
		}
	}
}

func TestLargeObject(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`{"x":0`)
	for i := range 500 {
		fmt.Fprintf(&b, `,"k%d":%d`, i, i)
	}
	doc := b.String() + "}"
	r := rand.New(rand.NewPCG(3, 4))
	var p Patch
	present := map[int]bool{}
	for i := range 500 {
		present[i] = true
	}
	for range 900 {
		i := r.IntN(500)
		path := jsontext.Pointer(fmt.Sprintf("/k%d", i))
		if present[i] && r.IntN(4) > 0 {
			p, present[i] = append(p, Operation{Op: Remove, Path: path}), false
		} else {
			p, present[i] = append(p, Operation{Op: Add, Path: path, Value: jsontext.Value("[1]")}), true
		}
	}
	checkApply(t, doc, p)

	// The same on copies, which share an index.
	doc = `{"o":` + doc + `}`
	var copies Patch
	for i, o := range p {
		if i%90 == 0 {
			copies = append(copies, Operation{Op: Copy, From: "/o", Path: jsontext.Pointer(fmt.Sprintf("/c%d", i))},
				Operation{Op: Copy, From: "/o", Path: "/old"})
		}
		o.Path = "/o" + o.Path
		copies = append(copies, o)
	}
	checkApply(t, doc, copies)
}

func TestErrorText(t *testing.T) {
	long := jsontext.Pointer("/" + strings.Repeat("é", 200))
	_, err := Patch{{Op: Remove, Path: "/x"}, {Op: Remove, Path: long}}.Apply([]byte(`{"x":1}`))
	if s := err.Error(); len(s) > 200 || !strings.HasPrefix(s, `delta: operation 1: "/é`) || !strings.HasSuffix(s, `…": no such location`) {
		t.Errorf("error = %s", s)
	}
	_, err = Lookup([]byte("{}"), "/a\nb")
	if s := err.Error(); s != `delta: "/a\nb": no such location` {
		t.Errorf("error = %s", s)
	}
	_, err = ApplyMerge([]byte("{}"), []byte(""))
	if s := err.Error(); s != "delta: invalid patch: unexpected EOF" && !strings.Contains(s, "unexpected EOF") {
		t.Errorf("error = %s", s)
	}
}

func TestCreatePatch(t *testing.T) {
	for _, tt := range []struct{ from, to, want string }{
		{`{"a":1.0,"b":[1]}`, `{"b":[1e0],"a":1}`, `[]`},
		{`{"a":1,"b":2}`, `{"b":3,"c":null}`, `[{"op":"remove","path":"/a"},{"op":"replace","path":"/b","value":3},{"op":"add","path":"/c","value":null}]`},
		{`{"a":{"b~/":{"c":1}}}`, `{"a":{"b~/":{"c":2}}}`, `[{"op":"replace","path":"/a/b~0~1/c","value":2}]`},
		{`[1,2,3]`, `[0,1,2,3]`, `[{"op":"add","path":"/0","value":0}]`},
		{`[1,2,3]`, `[1,3]`, `[{"op":"remove","path":"/1"}]`},
		{`[1,2,3]`, `[1,2,3,4,5]`, `[{"op":"add","path":"/3","value":4},{"op":"add","path":"/4","value":5}]`},
		{`[1,2,3,4]`, `[1]`, `[{"op":"remove","path":"/1"},{"op":"remove","path":"/1"},{"op":"remove","path":"/1"}]`},
		{`[1,{"id":1,"n":"x"},3]`, `[1,{"id":1,"n":"y"},3]`, `[{"op":"replace","path":"/1/n","value":"y"}]`},
		{`[1,2,3,4,5,6]`, `[2,3,0,5,6,7]`, `[{"op":"remove","path":"/0"},{"op":"replace","path":"/2","value":0},{"op":"add","path":"/5","value":7}]`},
		{`[]`, `{}`, `[{"op":"replace","path":"","value":{}}]`},
		{`9007199254740993`, `9007199254740992`, `[{"op":"replace","path":"","value":9007199254740992}]`},
	} {
		p, err := CreatePatch([]byte(tt.from), []byte(tt.to))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := json.Marshal(p); err != nil || string(got) != tt.want {
			t.Errorf("%s to %s:\ngot  %s, %v\nwant %s", tt.from, tt.to, got, err, tt.want)
		}
	}
	for _, in := range [][2]string{{`{`, `1`}, {`1`, `{`}} {
		_, err := CreatePatch([]byte(in[0]), []byte(in[1]))
		wantError(t, err, ErrDocument, -1, "")
		_, err = CreateMerge([]byte(in[0]), []byte(in[1]))
		wantError(t, err, ErrDocument, -1, "")
	}
}

func TestCreatePatchFallbacks(t *testing.T) {
	// More operations than allowed: one replacement.
	p, err := CreatePatch([]byte(`{"a":1,"b":2,"c":3}`), []byte(`{"a":2,"b":3,"c":4}`), MaxOps(2))
	if err != nil || len(p) != 1 || p[0].Path != "" || p[0].Op != Replace {
		t.Fatalf("got %v, %v", p, err)
	}
	// A long prefix repeated in many paths: one replacement.
	long := strings.Repeat("x", 1000)
	from, to := `{"`+long+`":[1,2,3,4,5,6]}`, `{"`+long+`":[2,3,4,5,6,1,8]}`
	p, err = CreatePatch([]byte(from), []byte(to), MaxBytes(3300))
	if err != nil || len(p) != 3 {
		t.Fatalf("got %d operations, %v", len(p), err)
	}
	p, err = CreatePatch([]byte(from), []byte(to), MaxBytes(1500))
	if err != nil || len(p) != 1 || p[0].Path != "" {
		t.Fatalf("got %v, %v", p, err)
	}
	// Arrays too different to align are compared by position.
	numbers := func(start, n int) string {
		var parts []string
		for i := range n {
			parts = append(parts, fmt.Sprint(start+i))
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	a, b := numbers(0, 800), numbers(10_000, 799)
	p, err = CreatePatch([]byte(a), []byte(b), MaxOps(5000))
	if err != nil || len(p) != 800 {
		t.Fatalf("got %d operations, %v", len(p), err)
	}
	got, err := p.Apply([]byte(a), MaxOps(5000))
	if err != nil {
		t.Fatal(err)
	}
	wantJSON(t, got, b)
	// Without steps left, too.
	d := newDiffer(limitsOf(nil))
	d.steps = 3
	if runs := d.align(5, 5, func(i, j int) bool { return i == j+1 }); runs != nil {
		t.Errorf("runs = %v", runs)
	}
}

func TestAlignIsLongest(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	d := newDiffer(limitsOf(nil))
	for range 20_000 {
		a, b := make([]byte, r.IntN(12)), make([]byte, r.IntN(12))
		for _, s := range [][]byte{a, b} {
			for i := range s {
				s[i] = byte('a' + r.IntN(4))
			}
		}
		runs := d.align(len(a), len(b), func(i, j int) bool { return a[i] == b[j] })
		d.steps = maxSteps
		common, i, j := 0, 0, 0
		for _, run := range runs {
			if run.i < i || run.j < j || run.n < 1 || string(a[run.i:run.i+run.n]) != string(b[run.j:run.j+run.n]) {
				t.Fatalf("%s %s: bad runs %v", a, b, runs)
			}
			i, j, common = run.i+run.n, run.j+run.n, common+run.n
		}
		if want := refLCS(a, b); common != want {
			t.Fatalf("%s %s: %d common elements, want %d", a, b, common, want)
		}
	}
}

func TestCreateRoundTrip(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(7, 8))
	merged := 0
	for range 10_000 {
		a := genJSON(r, 4)
		b := genJSON(r, 4)
		if r.IntN(2) == 0 { // a relative of a rather than a stranger
			if out, err := genPatch(t, r, refParse(t, []byte(a))).Apply([]byte(a)); err == nil {
				b = string(out)
			}
		}
		if checkCreate(t, a, b) {
			merged++
		}
	}
	if merged < 5000 {
		t.Errorf("only %d merge patches", merged)
	}
}

// checkCreate verifies apply(a, create(a, b)) == b for both formats. It
// reports whether a merge patch exists.
func checkCreate(t *testing.T, a, b string, opts ...Option) bool {
	t.Helper()
	want := refParse(t, []byte(b))
	p, err := CreatePatch([]byte(a), []byte(b), opts...)
	if err != nil {
		t.Fatalf("CreatePatch(%s, %s): %v", a, b, err)
	}
	if refEqual(refParse(t, []byte(a)), want) != (len(p) == 0) {
		t.Fatalf("CreatePatch(%s, %s) = %v", a, b, p)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if p, err = ParsePatch(data, opts...); err != nil {
		t.Fatalf("ParsePatch(%s): %v", data, err)
	}
	got, err := p.Apply([]byte(a), opts...)
	if err != nil || !refEqual(refParse(t, got), want) {
		t.Fatalf("from %s\nto   %s\npatch %s\ngot %s, %v", a, b, data, got, err)
	}

	m, err := CreateMerge([]byte(a), []byte(b), opts...)
	if expressible := refExpressible(refParse(t, []byte(a)), want); expressible != (err == nil) {
		t.Fatalf("CreateMerge(%s, %s) = %s, %v; expressible: %t", a, b, m, err, expressible)
	}
	if err != nil {
		e, _ := errors.AsType[*Error](err)
		if v, lookupErr := refGet(want, refTokens(e.Path)); !errors.Is(err, ErrNull) || lookupErr != nil || v != nil {
			t.Fatalf("CreateMerge(%s, %s): %v", a, b, err)
		}
		return false
	}
	if got, err = ApplyMerge([]byte(a), m, opts...); err != nil || !refEqual(refParse(t, got), want) {
		t.Fatalf("from %s\nto   %s\nmerge patch %s\ngot %s, %v", a, b, m, got, err)
	}
	return true
}

// refExpressible reports whether a merge patch can turn a into b: it can
// unless b has a null member that a lacks at the same place.
func refExpressible(a, b any) bool {
	to, ok := b.(map[string]any)
	if !ok {
		return true
	}
	from, _ := a.(map[string]any)
	for k, v := range to {
		old, had := from[k]
		if v == nil && (!had || old != nil) || !refExpressible(old, v) {
			return false
		}
	}
	return true
}

func TestDecimal(t *testing.T) {
	texts := []string{"0", "-0", "0.0", "0e5", "1", "-1", "1.0", "10e-1", "0.1e1", "100", "1e2", "1E+2", "0.001", "1e-3", "9007199254740993", "9007199254740992", "1e300", "10e299"}
	for _, a := range texts {
		for _, b := range texts {
			want := num(a).rat().Cmp(num(b).rat()) == 0
			if got := decimalOf(a) == decimalOf(b); got != want {
				t.Errorf("%s == %s: %t", a, b, got)
			}
		}
	}
	if !exponentOK("1e-1000000000000000000") || exponentOK("1e1000000000000000001") {
		t.Error("exponentOK")
	}
}
