package delta

import (
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newRand(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, seed+1)) }

type settings struct {
	Theme string         `json:"theme"`
	Size  int8           `json:"size"`
	Extra map[string]any `json:"extra"`
}

type profile struct {
	*Base
	Name     string               `json:"name"`
	Age      *int                 `json:"age"`
	Balance  int64                `json:"balance,string"`
	Address  *address             `json:"address"`
	Settings settings             `json:"settings"`
	Members  map[string]*settings `json:"members"`
	Ports    map[uint16]string    `json:"ports"`
	Hosts    map[netip.Addr]int   `json:"hosts"`
	Tags     []string             `json:"tags"`
	Items    []item               `json:"items"`
	Timeout  time.Duration        `json:"timeout"`
	Meta     any                  `json:"meta"`
	Raw      jsontext.Value       `json:"raw"`
	Point    point                `json:"point"`
	Hash     string               `json:"-" delta:"sensitive"`
	hidden   int
}

type Base struct {
	ID   int    `json:"id"`
	Note string `json:"note"`
}

// point encodes itself.
type point struct{ x, y int }

func (p point) MarshalJSON() ([]byte, error) {
	return fmt.Appendf(nil, `{"x":%d,"y":%d}`, p.x, p.y), nil
}
func (p *point) UnmarshalJSON(b []byte) error {
	var v struct{ X, Y int }
	if err := json.Unmarshal(b, &v, json.MatchCaseInsensitiveNames(true)); err != nil {
		return err
	}
	if v.X < 0 {
		return fmt.Errorf("negative %d", v.X)
	}
	*p = point{v.X, v.Y}
	return nil
}

func newProfile() profile {
	return profile{
		Base: &Base{ID: 1, Note: "n"}, Name: "Ann", Age: new(30), Balance: 5, Address: &address{"Oslo", "1"},
		Settings: settings{Theme: "dark", Size: 1, Extra: map[string]any{"a": 1}},
		Members:  map[string]*settings{"bob": {Theme: "light", Size: 2}},
		Ports:    map[uint16]string{80: "http"}, Hosts: map[netip.Addr]int{netip.MustParseAddr("::1"): 1},
		Tags: []string{"a", "b"}, Items: []item{{SKU: "x"}}, Timeout: time.Second,
		Meta: map[string]any{"n": 9007199254740993, "s": "x", "o": map[string]any{"p": 1.5}},
		Raw:  jsontext.Value(`{"k":12345678901234567890}`), Point: point{1, 2}, Hash: "h", hidden: 7,
	}
}

func dump(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v, marshalOptions)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMerge(t *testing.T) {
	for _, tt := range []struct{ patch, allow, want string }{
		{`{}`, "", ``},
		{`{"name":"Bob","age":null}`, "", `/name: "Ann" -> "Bob"; /age: 30 -> null`},
		{`{"balance":"9007199254740993","timeout":"1m30s"}`, "", `/balance: "5" -> "9007199254740993"; /timeout: "1s" -> "1m30s"`},
		{`{"timeout":null}`, "", `/timeout: "1s" -> "0s"`},
		{`{"address":{"city":"Rome"}}`, "/address/city", `/address/city: "Oslo" -> "Rome"`},
		{`{"address":null}`, "/address", `/address: {"city":"Oslo","zip":"1"} -> null`},
		{`{"id":2,"note":null}`, "/id /note", `/id: 1 -> 2; /note: "n" -> ""`},
		{`{"settings":{"size":-3,"extra":{"a":null,"b":{"c":null,"d":1}}}}`, "/settings/size /settings/extra", `/settings/size: 1 -> -3; /settings/extra/a: 1 -> ; /settings/extra/b:  -> {"d":1}`},
		{`{"members":{"bob":{"size":9},"eve":{"theme":"red"}}}`, "", `/members/bob/size: 2 -> 9; /members/eve:  -> {"theme":"red","size":0,"extra":{}}`},
		{`{"members":{"bob":null}}`, "/members/bob", `/members/bob: {"theme":"light","size":2,"extra":{}} -> `},
		{`{"ports":{"80":null,"443":"https"},"hosts":{"::2":2}}`, "", `/ports/80: "http" -> ; /ports/443:  -> "https"; /hosts/::2:  -> 2`},
		{`{"tags":["c"],"items":[{"sku":"y","price":1}]}`, "", `/tags/0: "a" -> "c"; /tags/1: "b" -> ; /items/0/sku: "x" -> "y"; /items/0/price: 0 -> 1`},
		{`{"meta":{"s":null,"o":{"q":true}}}`, "/meta/s /meta/o/q", `/meta/o/q:  -> true; /meta/s: "x" -> `},
		{`{"meta":[1]}`, "/meta", `/meta: {"n":9007199254740993,"o":{"p":1.5},"s":"x"} -> [1]`},
		{`{"raw":{"j":98765432109876543210}}`, "/raw/j", `/raw/j:  -> 98765432109876543210`},
		{`{"point":{"y":5}}`, "/point/y", `/point/y: 2 -> 5`},
	} {
		p := newProfile()
		before, text := p, dump(t, p)
		var allow Paths
		for path := range strings.SplitSeq(tt.allow, " ") {
			allow = append(allow, jsontext.Pointer(path))
		}
		if err := Merge(&p, []byte(tt.patch), allow); err != nil {
			t.Errorf("%s: %v", tt.patch, err)
			continue
		}
		list, err := Summarize(before, p)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.ReplaceAll(strings.TrimSpace(changes(list)), "\n", "; "); got != strings.TrimSpace(tt.want) {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.patch, got, tt.want)
		}
		if dump(t, before) != text {
			t.Errorf("%s: the copy made before changed too:\n%s\n%s", tt.patch, text, dump(t, before))
		}
		if p.hidden != 7 || p.Hash != "h" {
			t.Errorf("%s: fields JSON does not see changed", tt.patch)
		}
	}
}

func TestMergeCreates(t *testing.T) {
	var p profile
	patch := `{"id":1,"note":"x","age":3,"address":{"city":"Oslo"},"members":{"a":{"size":1}},"ports":{"1":"x"},"meta":{"a":{"b":null}},"raw":{"a":1},"settings":{"extra":{"x":1}}}`
	if err := Merge(&p, []byte(patch), Paths{""}); err != nil {
		t.Fatal(err)
	}
	if p.Base == nil || p.ID != 1 || p.Note != "x" || *p.Age != 3 || p.Address.City != "Oslo" || p.Members["a"].Size != 1 ||
		p.Ports[1] != "x" || dump(t, p.Meta) != `{"a":{}}` || string(p.Raw) != `{"a":1}` || p.Settings.Extra["x"] != 1.0 {
		t.Errorf("got %s", dump(t, p))
	}
	p = profile{}
	if err := Merge(&p, []byte(`{"id":null,"address":null,"meta":null}`), Paths{""}); err != nil || !reflect.DeepEqual(p, profile{}) {
		t.Errorf("got %+v, %v", p, err)
	}
}

func TestMergeNumbersInInterfaces(t *testing.T) {
	var v struct{ A any }
	if err := Merge(&v, []byte(`{"A":[1,1.5,-0,9007199254740992,9007199254740993,1e400,6.02e23,null,"x"]}`), Paths{"/A"}); err != nil {
		t.Fatal(err)
	}
	want := []any{1.0, 1.5, 0.0, 9007199254740992.0, jsonv1.Number("9007199254740993"), jsonv1.Number("1e400"), 6.02e23, nil, "x"}
	if !reflect.DeepEqual(v.A, want) {
		t.Errorf("got %#v", v.A)
	}
}

func TestMergeErrors(t *testing.T) {
	for _, tt := range []struct {
		patch, allow string
		kind         error
		path         jsontext.Pointer
	}{
		{`{`, "/name", ErrPatch, ""},
		{`{"name":1,"name":2}`, "/name", ErrPatch, "/name"},
		{`[1]`, "", ErrPatch, ""},
		{`null`, "", ErrPatch, ""},
		// The allow-list.
		{`{"name":"x","age":1}`, "/name", ErrNotAllowed, "/age"},
		{`{"name":"Ann"}`, "/age", ErrNotAllowed, "/name"},
		{`{"nope":1}`, "/name", ErrNotAllowed, "/nope"},
		{`{"Name":"x"}`, "/name", ErrNotAllowed, "/Name"},
		{`{"address":null}`, "/address/city", ErrNotAllowed, "/address"},
		{`{"address":{}}`, "/address/city", ErrNotAllowed, "/address"},
		{`{"address":"x"}`, "/address/city", ErrNotAllowed, "/address"},
		{`{"address":{"city":"x","zip":"2"}}`, "/address/city", ErrNotAllowed, "/address/zip"},
		{`{"meta":{"s":{"x":1}}}`, "/meta/s/x", ErrNotAllowed, "/meta/s"},
		{`{"point":{"Y":5}}`, "/point/y", ErrNotAllowed, "/point/Y"},
		{`{"members":{"eve":{"size":1}}}`, "/members/bob", ErrNotAllowed, "/members/eve"},
		// Mistakes in the allow-list.
		{`{}`, "/nope", ErrType, "/nope"},
		{`{}`, "/Hash", ErrType, "/Hash"},
		{`{}`, "/tags/0", ErrType, "/tags/0"},
		{`{}`, "/name/x", ErrType, "/name/x"},
		{`{}`, "name", ErrType, "name"},
		{`{}`, "/members/bob/nope", ErrType, "/members/bob/nope"},
		// Values that do not fit.
		{`{"nope":1}`, "", ErrNotFound, "/nope"},
		{`{"Hash":"x"}`, "", ErrNotFound, "/Hash"},
		{`{"hidden":1}`, "", ErrNotFound, "/hidden"},
		{`{"settings":{"nope":1}}`, "/settings", ErrNotFound, "/settings/nope"},
		{`{"items":[{"sku":"a"},{"nope":1}]}`, "", ErrNotFound, "/items/1/nope"},
		{`{"name":1}`, "", ErrType, "/name"},
		{`{"name":{"a":1}}`, "", ErrType, "/name"},
		{`{"balance":7}`, "", ErrType, "/balance"},
		{`{"settings":{"size":1234}}`, "", ErrType, "/settings/size"},
		{`{"settings":[]}`, "", ErrType, "/settings"},
		{`{"items":[{"price":1.5}]}`, "", ErrType, "/items/0/price"},
		{`{"ports":{"x":"y"}}`, "", ErrType, "/ports/x"},
		{`{"ports":{"70000":"y"}}`, "", ErrType, "/ports/70000"},
		{`{"timeout":5}`, "", ErrType, "/timeout"},
		{`{"timeout":""}`, "", ErrType, "/timeout"},
		{`{"point":{"x":-1234}}`, "", ErrType, "/point"},
		{`{"hosts":{"0:0:0:0:0:0:0:1":1,"::1":null}}`, "", ErrPatch, "/hosts/::1"},
	} {
		// The first member applies, so that a failure has something to undo.
		p := newProfile()
		want := dump(t, p)
		copied := p
		patch := tt.patch
		var allow Paths
		for path := range strings.SplitSeq(tt.allow, " ") {
			allow = append(allow, jsontext.Pointer(path))
		}
		if tt.allow == "" && strings.HasPrefix(patch, `{"`) && !strings.HasPrefix(patch, `{"name"`) {
			patch = `{"name":"changed","members":{"bob":null},` + patch[1:]
		}
		err := Merge(&p, []byte(patch), allow)
		t.Run(tt.patch, func(t *testing.T) { wantError(t, err, tt.kind, -1, tt.path) })
		if dump(t, p) != want || !reflect.DeepEqual(p, copied) {
			t.Errorf("%s: a failed Merge changed the struct", tt.patch)
		}
		if strings.Contains(err.Error(), "1234") {
			t.Errorf("%s: the message holds the value: %v", tt.patch, err)
		}
	}
	wantError(t, Merge[profile](nil, []byte(`{}`), nil), ErrType, -1, "")
	wantError(t, Merge(new(5), []byte(`{}`), nil), ErrType, -1, "")
	wantError(t, Merge(new(new(profile)), []byte(`{}`), nil), ErrType, -1, "")
	if err := Merge(new(profile), []byte(`{}`), nil); err != nil {
		t.Error(err)
	}
}

func TestMergeUnusableTypes(t *testing.T) {
	type base struct{ X int }
	type T struct {
		*base
		C   chan int
		M   map[badKey]int
		K   map[any]int
		F   failing
		I   fmt.Stringer
		Bad struct {
			A int `delta:"typo"`
		}
	}
	for patch, path := range map[string]jsontext.Pointer{
		`{"X":1}`: "/X", `{"C":1}`: "/C", `{"C":{"a":1}}`: "/C", `{"M":{"a":1}}`: "/M/a", `{"F":{"N":2}}`: "/F", `{"I":1}`: "/I", `{"Bad":{"A":1}}`: "/Bad",
	} {
		wantError(t, Merge(&T{F: failing{1}}, []byte(patch), Paths{""}), ErrType, -1, path)
	}
	wantError(t, Merge(&T{}, []byte(`{}`), Paths{"/Bad/A"}), ErrType, -1, "/Bad/A")
	var v T
	if err := Merge(&v, []byte(`{"K":{"a":1}}`), Paths{""}); err != nil || v.K["a"] != 1 {
		t.Errorf("got %v, %v", v, err)
	}
	// Merging into JSON values respects the limits.
	r := struct{ R jsontext.Value }{jsontext.Value(`{"a":"` + strings.Repeat("x", 50) + `"}`)}
	if err := Merge(&r, []byte(`{"R":{"b":1}}`), Paths{""}, MaxBytes(60)); !errors.Is(err, ErrLimit) {
		t.Errorf("result: %v", err)
	}
	if err := Merge(&r, []byte(`{"R":{"b":1}}`), Paths{""}, MaxBytes(20)); !errors.Is(err, ErrLimit) {
		t.Errorf("old value: %v", err)
	}
}

// Merging into a struct must agree with merging into its JSON.
func TestMergeAgainstApplyMerge(t *testing.T) {
	t.Parallel()
	type leaf struct {
		A jsontext.Value `json:"a,omitzero"`
	}
	type T struct {
		A jsontext.Value            `json:"a,omitzero"`
		B map[string]jsontext.Value `json:"b,omitzero"`
		C *leaf                     `json:"c,omitzero"`
	}
	r := newRand(21)
	member := func() string {
		s := genJSON(r, 3)
		for s == "null" {
			s = genJSON(r, 3)
		}
		return s
	}
	for range 5000 {
		doc := fmt.Sprintf(`{"a":%s,"b":{"a":%s,"b":%s},"c":{"a":%s}}`, member(), member(), member(), member())
		if r.IntN(2) == 0 {
			doc = "{}"
		}
		patch := fmt.Sprintf(`{"a":%s,"b":{"a":%s,"c":%s},"c":{"a":%s}}`, genJSON(r, 3), genJSON(r, 3), genJSON(r, 3), genJSON(r, 3))
		if r.IntN(4) == 0 {
			patch = `{"c":null,"b":null}`
		}
		var v T
		if err := json.Unmarshal([]byte(doc), &v); err != nil {
			t.Fatal(err)
		}
		if err := Merge(&v, []byte(patch), Paths{""}); err != nil {
			t.Fatalf("%s + %s: %v", doc, patch, err)
		}
		want, err := ApplyMerge([]byte(doc), []byte(patch))
		if err != nil {
			t.Fatal(err)
		}
		if got := dump(t, v); !refEqual(refParse(t, []byte(got)), refParse(t, want)) {
			t.Fatalf("%s + %s:\ngot  %s\nwant %s", doc, patch, got, want)
		}
	}
}
