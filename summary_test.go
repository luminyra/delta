package delta

import (
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"testing"
	"time"
	"uuid"
)

type address struct {
	City string `json:"city"`
	Zip  string `json:"zip,omitempty"`
}

type audit struct {
	CreatedBy string `json:"created_by"`
}

type item struct {
	SKU   string `json:"sku"`
	Price int64  `json:"price"`
	Key   string `json:"key" delta:"sensitive"`
}

type account struct {
	audit
	ID       uuid.UUID         `json:"id"`
	Name     string            `json:"name"`
	Balance  int64             `json:"balance,string"`
	Address  *address          `json:"address"`
	Tags     []string          `json:"tags"`
	Items    []item            `json:"items"`
	Labels   map[string]string `json:"labels"`
	Limits   map[int]float64   `json:"limits"`
	Timeout  time.Duration     `json:"timeout"`
	Updated  time.Time         `json:"updated"`
	Seen     time.Time         `json:"seen" delta:"-"`
	Token    string            `json:"token" delta:"sensitive"`
	Password []byte            `json:"-" delta:"sensitive"`
	Internal int               `json:"-"`
	IP       netip.Addr        `json:"ip"`
	Meta     any               `json:"meta"`
	Raw      jsontext.Value    `json:"raw"`
	Photo    []byte            `json:"photo"`
	NoTag    bool
	private  int
}

// changes renders changes one per line.
func changes(list []Change) string {
	var b strings.Builder
	for _, c := range list {
		fmt.Fprintf(&b, "%s: %s -> %s", c.Path, []byte(c.Before), []byte(c.After))
		if c.Sensitive {
			b.WriteString(" (sensitive)")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func wantChanges[T any](t *testing.T, before, after T, want ...string) {
	t.Helper()
	got, err := Summarize(before, after)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(want, "\n")
	if text != "" {
		text += "\n"
	}
	if changes(got) != text {
		t.Fatalf("got:\n%swant:\n%s", changes(got), text)
	}
}

func TestSummarize(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 5, time.UTC)
	before := account{
		audit: audit{"ann"}, Name: "Ann", Balance: 9007199254740993, Address: &address{City: "Oslo"},
		Tags: []string{"a", "b", "c"}, Items: []item{{"x", 1, "k1"}, {"y", 2, "k2"}},
		Labels: map[string]string{"env": "dev", "a/b": "1"}, Limits: map[int]float64{1: 0.5},
		Timeout: time.Minute, Updated: now, Token: "t1", Password: []byte("p1"), IP: netip.MustParseAddr("::1"),
		Meta: map[string]any{"n": 1, "l": []any{true}}, Raw: jsontext.Value(`{"a":1, "b":2}`),
	}
	wantChanges(t, before, before)

	after := before
	after.private, after.Internal, after.Seen = 1, 1, now
	after.Updated = now.In(time.FixedZone("x", 3600))
	after.Raw = jsontext.Value(`{"b":2.0,"a":1}`)
	after.Photo = []byte{}
	wantChanges(t, before, after)

	after.ID = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	after.CreatedBy = "bob"
	after.Balance++
	after.Address = &address{City: "Rome", Zip: "1"}
	after.Tags = []string{"a", "c", "d"}
	after.Items = []item{{"x", 1, "k3"}, {"y", 3, "k2"}, {"z", 4, "k4"}}
	after.Labels = map[string]string{"env": "prod", "new": "x"}
	after.Limits = map[int]float64{1: math.NaN(), 2: 1e21, 3: math.Inf(1), 4: math.Inf(-1)}
	after.Timeout = 90 * time.Second
	after.Updated = now.Add(1)
	after.Token = "t2"
	after.Password = []byte("p2")
	after.IP = netip.Addr{}
	after.Meta = map[string]any{"n": 1.0, "l": []any{false}}
	after.Raw = jsontext.Value(`{"b":3}`)
	after.Photo = []byte{1}
	after.NoTag = true
	wantChanges(t, before, after,
		`/created_by: "ann" -> "bob"`,
		`/id: "00000000-0000-0000-0000-000000000000" -> "00000000-0000-0000-0000-000000000001"`,
		`/balance: "9007199254740993" -> "9007199254740994"`,
		`/address/city: "Oslo" -> "Rome"`,
		`/address/zip: "" -> "1"`,
		`/tags/1: "b" -> `,
		`/tags/2:  -> "d"`,
		`/items/0/key:  ->  (sensitive)`,
		`/items/1/price: 2 -> 3`,
		`/items/2:  -> {"sku":"z","price":4} (sensitive)`,
		`/labels/a~1b: "1" -> `,
		`/labels/env: "dev" -> "prod"`,
		`/labels/new:  -> "x"`,
		`/limits/1: 0.5 -> "NaN"`,
		`/limits/2:  -> 1e+21`,
		`/limits/3:  -> "Infinity"`,
		`/limits/4:  -> "-Infinity"`,
		`/timeout: "1m0s" -> "1m30s"`,
		`/updated: "2026-12-23T10:00:00.000000005Z" -> "2026-12-23T10:00:00.000000006Z"`,
		`/token:  ->  (sensitive)`,
		`/Password:  ->  (sensitive)`,
		`/ip: "::1" -> ""`,
		`/meta/l/0: true -> false`,
		`/raw/a: 1 -> `,
		`/raw/b: 2 -> 3`,
		`/photo: "" -> "AQ=="`,
		`/NoTag: false -> true`,
	)

	type option struct {
		Limit *int  `json:"limit,string"`
		On    bool  `json:"on"`
		U     uint8 `json:"u"`
	}
	wantChanges(t, option{Limit: new(1), On: true}, option{Limit: new(2), U: 9},
		`/limit: "1" -> "2"`, `/on: true -> false`, `/u: 0 -> 9`)

	// Pointers to structs, and nil on one side.
	wantChanges(t, &before, &before)
	wantChanges(t, &address{City: "a"}, nil, `: {"city":"a","zip":""} -> null`)
	gone := before
	gone.Address, gone.Tags, gone.Labels = nil, []string{}, nil
	wantChanges(t, before, gone, `/address: {"city":"Oslo","zip":""} -> null`,
		`/tags/0: "a" -> `, `/tags/1: "b" -> `, `/tags/2: "c" -> `, `/labels/a~1b: "1" -> `, `/labels/env: "dev" -> `)
}

func TestChangeJSON(t *testing.T) {
	list, err := Summarize(address{City: "a"}, address{City: "b"})
	if err != nil {
		t.Fatal(err)
	}
	list = append(list, Change{Path: "/x", After: jsontext.Value("null")}, Change{Path: "/y", Sensitive: true})
	const want = `[{"path":"/city","before":"a","after":"b"},{"path":"/x","after":null},{"path":"/y","sensitive":true}]`
	for name, marshal := range map[string]func(any) ([]byte, error){
		"v1": jsonv1.Marshal, "v2": func(v any) ([]byte, error) { return json.Marshal(v) },
	} {
		got, err := marshal(list)
		if err != nil || string(got) != want {
			t.Errorf("%s: got %s, %v", name, got, err)
		}
		var back []Change
		if err := jsonv1.Unmarshal(got, &back); err != nil || changes(back) != changes(list) {
			t.Errorf("%s: read back %v, %v", name, back, err)
		}
	}
}

// secret encodes every value the same way.
type secret string

func (secret) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }

type secretBytes []byte

func (secretBytes) MarshalText() ([]byte, error) { return []byte("***"), nil }

// money keeps its state unexported but can compare itself.
type money struct{ cents int }

func (m *money) Equal(o *money) bool { return m.cents == o.cents }

// fold is a struct that is equal to another whatever the case.
type fold struct{ Text string }

func (f fold) Equal(o fold) bool { return strings.EqualFold(f.Text, o.Text) }

type equaler interface{ Equal(equaler) bool }

type viaInterface struct{ N int }

func (v viaInterface) Equal(o equaler) bool { return v.N/10 == o.(viaInterface).N/10 }

type notEqual struct{ N int }

func (notEqual) Equal(string) bool { panic("not an Equal method for this type") }

func TestSummarizeTypes(t *testing.T) {
	type T struct {
		S  secret
		B  secretBytes
		M  money
		F  []fold
		I  viaInterface
		E  notEqual
		A  any
		At []time.Time
		L  []secret
		D  *secret
	}
	x, y := secret("x"), secret("y")
	at := time.Unix(0, 0).UTC()
	a := T{S: "1", B: secretBytes("1"), M: money{1}, F: []fold{{"a"}, {"b"}}, I: viaInterface{1}, A: at, At: []time.Time{at, at.Add(1), at.Add(2)}, L: []secret{"a", "b", "c"}, D: &x}
	b := T{S: "1", B: secretBytes("1"), M: money{1}, F: []fold{{"A"}, {"B"}}, I: viaInterface{2}, A: at.Local(), At: []time.Time{at.Local(), at.Add(1), at.Add(2)}, L: []secret{"a", "b", "c"}, D: new(x)}
	wantChanges(t, a, b)
	b = T{S: "2", B: secretBytes("2"), M: money{2}, F: []fold{{"B"}}, I: viaInterface{12}, E: notEqual{1}, A: at.Format(time.RFC3339Nano), At: []time.Time{at.Add(1), at.Add(2)}, L: []secret{"b", "c"}, D: &y}
	wantChanges(t, a, b,
		`/S: "***" -> "***"`, `/B: "***" -> "***"`, `/M: {} -> {}`, `/F/0: {"Text":"a"} -> `, `/I/N: 1 -> 12`, `/E/N: 0 -> 1`,
		`/At/0: "1970-01-01T00:00:00Z" -> `, `/L/0: "***" -> `, `/D: "***" -> "***"`)
}

func TestSummarizeEmbedded(t *testing.T) {
	type Deep struct {
		ID   int
		Name string
	}
	type Left struct {
		Deep
		Both int
	}
	type Right struct{ Both int }
	type creds struct{ User, Pass string }
	type Named struct{ N int }
	type T struct {
		Left
		*Right
		creds `delta:"sensitive"`
		Named `json:"named"`
		Other Named `json:"-" delta:"-"`
		Name  string
		Dup   int
		Tag   int `json:"Dup2"`
	}
	a := T{}
	b := T{Left: Left{Deep: Deep{ID: 1, Name: "hidden by T.Name"}, Both: 1}, Right: &Right{2}, creds: creds{"u", "p"}, Named: Named{3}, Name: "n"}
	wantChanges(t, a, b, `/ID: 0 -> 1`, `/User:  ->  (sensitive)`, `/Pass:  ->  (sensitive)`, `/named/N: 0 -> 3`, `/Name: "" -> "n"`)

	type P struct {
		*Right
		X int
	}
	wantChanges(t, P{}, P{Right: &Right{2}}, `/Both:  -> 2`)
	type S struct {
		*creds `delta:"sensitive"`
		Omit   *Left `json:",embed" delta:"-"`
	}
	wantChanges(t, S{}, S{creds: &creds{"u", "p"}, Omit: &Left{Both: 1}}, `/User:  ->  (sensitive)`, `/Pass:  ->  (sensitive)`)
}

type loop struct {
	Name string
	Next *loop
	Any  any
}

type failing struct{ N int }

func (failing) MarshalJSON() ([]byte, error) { return nil, errors.New("hunter2") }

type badKey struct{ A int }

type sameKey int

func (sameKey) MarshalText() ([]byte, error) { return []byte("k"), nil }

type boolKey bool

func TestSummarizeErrors(t *testing.T) {
	cycle := &loop{Name: "a"}
	cycle.Next = cycle
	self := &loop{}
	self.Any = []any{self, self}
	for name, tt := range map[string]struct {
		err  error
		kind error
		path string
	}{
		"cycle":       {second(Summarize(cycle, cycle)), ErrLimit, "/Next"},
		"wide cycle":  {second(Summarize(self, self)), ErrLimit, "/Any/0/Any/0"},
		"not struct":  {second(Summarize(1, 2)), ErrType, ""},
		"time":        {second(Summarize(time.Time{}, time.Time{})), ErrType, ""},
		"any":         {second(Summarize[any](address{}, address{})), ErrType, ""},
		"nil any":     {second(Summarize[any](nil, nil)), ErrType, ""},
		"chan":        {second(Summarize(struct{ C chan int }{}, struct{ C chan int }{})), ErrType, "/C"},
		"func in any": {second(Summarize(struct{ A []any }{[]any{1, func() {}}}, struct{ A []any }{})), ErrType, "/A/1"},
		"blind":       {second(Summarize(struct{ E struct{ x int } }{}, struct{ E struct{ x int } }{})), ErrType, "/E"},
		"tag": {second(Summarize(struct {
			A int `delta:"secret"`
		}{}, struct {
			A int `delta:"secret"`
		}{})), ErrType, ""},
		"unexported": {second(Summarize(struct {
			a int `delta:"sensitive"`
		}{}, struct {
			a int `delta:"sensitive"`
		}{})), ErrType, ""},
		"duplicate": {second(Summarize(struct {
			A int `json:"B"`
			B int
		}{}, struct {
			A int `json:"B"`
			B int
		}{})), ErrType, ""},
		"quoted": {second(Summarize(struct {
			A int `json:"'x'"`
		}{}, struct {
			A int `json:"'x'"`
		}{})), ErrType, ""},
		"embed": {second(Summarize(struct {
			A map[string]int `json:",embed"`
		}{}, struct {
			A map[string]int `json:",embed"`
		}{})), ErrType, ""},
		"marshaler":  {second(Summarize(struct{ F failing }{}, struct{ F failing }{})), ErrType, "/F"},
		"raw":        {second(Summarize(struct{ R jsonv1.Number }{"1"}, struct{ R jsonv1.Number }{"x"})), ErrType, "/R"},
		"struct key": {second(Summarize(struct{ M map[badKey]int }{map[badKey]int{{}: 1}}, struct{ M map[badKey]int }{})), ErrType, "/M"},
		"bool key":   {second(Summarize(struct{ M map[boolKey]int }{map[boolKey]int{true: 1}}, struct{ M map[boolKey]int }{})), ErrType, "/M"},
		"same key":   {second(Summarize(struct{ M map[sameKey]int }{map[sameKey]int{1: 1, 2: 2}}, struct{ M map[sameKey]int }{})), ErrType, "/M"},
	} {
		e, ok := errors.AsType[*Error](tt.err)
		if !ok || !errors.Is(tt.err, tt.kind) || !strings.HasPrefix(string(e.Path), tt.path) || strings.Contains(tt.err.Error(), "hunter2") {
			t.Errorf("%s: error = %v", name, tt.err)
		}
	}
	// The cause is there for those who ask.
	_, err := Summarize(struct{ F failing }{}, struct{ F failing }{})
	if r, ok := errors.AsType[*json.SemanticError](err); !ok || !strings.Contains(r.Error(), "hunter2") {
		t.Errorf("cause = %v", err)
	}
}

func TestSummarizeLimits(t *testing.T) {
	type T struct {
		S string
		L []int
		M map[string]int
		R jsontext.Value
		N []struct{}
		E map[string]struct{}
	}
	long := strings.Repeat("x", 100)
	for name, v := range map[string]T{
		"string": {S: long}, "list": {L: make([]int, 100)}, "map key": {M: map[string]int{long: 1}},
		"raw": {R: jsontext.Value(`"` + long + `"`)}, "raw depth": {R: jsontext.Value(strings.Repeat("[", 20) + strings.Repeat("]", 20))},
		"empty structs": {N: make([]struct{}, 1<<40)},
	} {
		if _, err := Summarize(v, T{}, MaxBytes(90), MaxDepth(10)); !errors.Is(err, ErrLimit) {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := T{M: map[string]int{}}
	for i := range 200 {
		many.M[fmt.Sprint(i)] = i
	}
	if _, err := Summarize(many, T{}, MaxBytes(300)); !errors.Is(err, ErrLimit) {
		t.Errorf("map: %v", err)
	}
	// A long key repeated in the path of every change below it.
	deep := func(n int) struct{ M map[string][]int } {
		s := struct{ M map[string][]int }{map[string][]int{long: make([]int, 20)}}
		for i := range s.M[long] {
			s.M[long][i] = n + i
		}
		return s
	}
	got, err := Summarize(deep(0), deep(100), MaxBytes(1000))
	if !errors.Is(err, ErrLimit) || got != nil {
		t.Errorf("paths: %v, %v", got, err)
	}
	if got, err := Summarize(deep(0), deep(100)); err != nil || len(got) != 20 {
		t.Errorf("got %d changes, %v", len(got), err)
	}
}

func TestSummarizeInvalidUTF8(t *testing.T) {
	type T struct {
		S string
		M map[string]secret
	}
	wantChanges(t, T{S: "a\xff", M: map[string]secret{"k\xff": "1"}}, T{}, "/S: \"a\ufffd\" -> \"\"", "/M/k\ufffd: \"***\" -> ")
}

// The summary of two documents held in any must agree with whether they are
// equal, and each change must hold the values found at its path.
func TestSummarizeAgainstReference(t *testing.T) {
	t.Parallel()
	type T struct{ V jsontext.Value }
	r := newRand(11)
	for range 10_000 {
		a, b := genJSON(r, 4), genJSON(r, 4)
		if r.IntN(2) == 0 {
			if out, err := genPatch(t, r, refParse(t, []byte(a))).Apply([]byte(a)); err == nil {
				b = string(out)
			}
		}
		list, err := Summarize(T{jsontext.Value(a)}, T{jsontext.Value(b)})
		if err != nil {
			t.Fatal(err)
		}
		from, to := refParse(t, []byte(a)), refParse(t, []byte(b))
		if refEqual(from, to) != (len(list) == 0) {
			t.Fatalf("%s to %s: %s", a, b, changes(list))
		}
		for _, c := range list {
			path := refTokens(c.Path)[1:]
			if c.After != nil {
				if v, err := refGet(to, path); err != nil || !refEqual(v, refParse(t, c.After)) {
					t.Fatalf("%s to %s: %s", a, b, changes(list))
				}
			}
			if c.Before == nil && c.After == nil || c.Sensitive {
				t.Fatalf("%s to %s: %s", a, b, changes(list))
			}
		}
	}
}
