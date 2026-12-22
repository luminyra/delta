package delta

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"time"
)

// Change is one difference between two values of a Go type. It encodes as a
// JSON object that suits an audit record or a review screen.
type Change struct {
	// Path locates the value by JSON field names, map keys and array
	// indexes. The index of an array element is its position in the after
	// value, or in the before value for an element that was removed.
	Path jsontext.Pointer `json:"path"`
	// Before and After are the JSON values at Path. One is nil if there
	// was no value: a map entry or array element that was added or removed.
	// A nil pointer is JSON null.
	Before jsontext.Value `json:"before,omitzero"`
	After  jsontext.Value `json:"after,omitzero"`
	// Sensitive reports that something was withheld. If the field at Path
	// is marked sensitive, Before and After are both nil. Otherwise they are
	// values that contain sensitive fields, which are left out of them.
	Sensitive bool `json:"sensitive,omitzero"`
}

// Summarize lists the differences between two values of a struct type, or of
// a pointer to one, in the order of the fields. It returns nil if there are
// none.
//
// Fields are named as encoding/json names them, embedded structs included,
// and fields that JSON leaves out are ignored. Nested structs, pointers, maps,
// slices and interfaces are compared inside; slices are aligned as in
// [CreatePatch]. Zero values are shown even if a json tag has omitzero or
// omitempty. A delta tag changes how a field is treated:
//
//	UpdatedAt time.Time `json:"updated_at" delta:"-"`        // never reported
//	Token     string    `json:"token" delta:"sensitive"`     // reported without its values
//	Hash      []byte    `json:"-" delta:"sensitive"`         // reported as /Hash
//
// Two values of a type with a method Equal(T) bool are the same if it says so;
// for time.Time that means the same instant. Types that encode themselves are
// compared by their JSON. A nil slice or map equals an empty one. A
// time.Duration is shown as a string such as "1m30s", bytes in base64, and a
// float that is not finite as "NaN", "Infinity" or "-Infinity".
//
// Summarize reads the values and does not modify them. It fails with
// [ErrType] for a type JSON cannot encode, such as a channel, or for an unknown
// delta tag, and with [ErrLimit] for values beyond the limits, which includes
// any that contain themselves; omit such fields with delta:"-". Unexported
// fields are not seen, so give a type that keeps its state in them an Equal
// method or a JSON encoding.
func Summarize[T any](before, after T, opts ...Option) ([]Change, error) {
	return summarize(reflect.ValueOf(&before).Elem(), reflect.ValueOf(&after).Elem(), limitsOf(opts))
}

func summarize(before, after reflect.Value, lim limits) ([]Change, error) {
	t := before.Type()
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if infoOf(t).class != structure {
		return nil, fail("", fmt.Errorf("%w: %s is not a plain struct", ErrType, before.Type()))
	}
	var trees [2]*node
	for i, v := range []reflect.Value{before, after} {
		var err error
		b := builder{lim: lim, left: lim.bytes}
		if trees[i], err = b.value(v, false, 0, nil); err != nil {
			return nil, err
		}
	}
	s := summary{differ: newDiffer(lim)}
	s.diff(trees[0], trees[1], nil)
	return s.changes, s.err
}

type summary struct {
	*differ
	changes []Change
	used    int
	err     error
}

func (s *summary) emit(at *trail, before, after *node) {
	if s.err != nil {
		return
	}
	var c Change
	if c.Path, s.err = s.path(at, &s.used); s.err != nil {
		s.changes = nil
		return
	}
	if before != nil {
		c.Before = before.encode()
		c.Sensitive = before.hides
	}
	if after != nil {
		c.After = after.encode()
		c.Sensitive = c.Sensitive || after.hides
	}
	s.changes = append(s.changes, c)
}

// member reports the change of an object member, of which one may be nil.
func (s *summary) member(at *trail, a, b *member) {
	switch {
	case a != nil && b != nil && !a.sensitive:
		s.diff(a.val, b.val, at)
	case a != nil && b != nil && s.same(a.val, b.val):
	case (cmp.Or(a, b)).sensitive:
		if s.emit(at, nil, nil); s.err == nil {
			s.changes[len(s.changes)-1].Sensitive = true
		}
	case a == nil:
		s.emit(at, nil, b.val)
	default:
		s.emit(at, a.val, nil)
	}
}

func (s *summary) diff(a, b *node, at *trail) {
	whole := a.orig != nil && a.orig.whole || b.orig != nil && b.orig.whole
	switch {
	case s.err != nil || s.same(a, b):
	case a.kind == object && b.kind == object && !whole:
		for m := range a.members() {
			s.member(at.to(m.name), m, b.member(m.name))
		}
		for m := range b.members() {
			if a.member(m.name) == nil {
				s.member(at.to(m.name), nil, m)
			}
		}
	case a.kind == array && b.kind == array && !whole:
		for g := range s.gaps(a.box.items, b.box.items) {
			for ; g.i < g.iEnd && g.j < g.jEnd; g.i, g.j = g.i+1, g.j+1 {
				s.diff(a.box.items[g.i], b.box.items[g.j], at.to(strconv.Itoa(g.j)))
			}
			for ; g.i < g.iEnd; g.i++ {
				s.emit(at.to(strconv.Itoa(g.i)), a.box.items[g.i], nil)
			}
			for ; g.j < g.jEnd; g.j++ {
				s.emit(at.to(strconv.Itoa(g.j)), nil, b.box.items[g.j])
			}
		}
	default:
		s.emit(at, a, b)
	}
}

// origin is the Go value behind a node, for types whose JSON does not settle
// whether two values are equal.
type origin struct {
	val reflect.Value
	// equal is the type's Equal method, or compares scalars that encode
	// themselves.
	equal func(a, b reflect.Value) bool
	// key, if set, is the same for equal values and for no others.
	key string
	// whole says to report a change of the value itself, not inside it.
	whole bool
}

// builder turns Go values into nodes.
type builder struct {
	lim  limits
	left int // bytes the tree may still take
}

func (b *builder) scalar(kind jsontext.Kind, text string, at *trail) (*node, error) {
	if b.left -= len(text) + 1; b.left < 0 {
		return nil, fail(at.pointer(), b.lim.tooLarge("value"))
	}
	return &node{kind: kind, text: text}, nil
}

// value converts v. quoted says to encode a number as a string, depth is the
// number of values around v.
func (b *builder) value(v reflect.Value, quoted bool, depth int, at *trail) (*node, error) {
	if !v.IsValid() {
		return b.scalar(null, "null", at)
	}
	info := infoOf(v.Type())
	if info.err != nil {
		return nil, fail(at.pointer(), info.err)
	}
	if depth > b.lim.depth {
		return nil, fail(at.pointer(), fmt.Errorf("%w, or contains itself", b.lim.tooDeep()))
	}
	switch info.class {
	case basic:
		text, kind := basicText(v, quoted)
		return b.scalar(kind, text, at)
	case opaque:
		return b.opaque(v, info, at)
	case pointer, dynamic:
		if v.IsNil() {
			return b.scalar(null, "null", at)
		}
		return b.value(v.Elem(), quoted, depth+1, at)
	case unsupported:
		return nil, fail(at.pointer(), fmt.Errorf("%w: JSON cannot encode %s", ErrType, v.Type()))
	}
	if b.left -= 3; b.left < 0 {
		return nil, fail(at.pointer(), b.lim.tooLarge("value"))
	}
	n := &node{kind: object, box: &box{}}
	var err error
	switch info.class {
	case list:
		n.kind = array
		n.box.items = make([]*node, 0, min(v.Len(), b.left))
		for i := 0; i < v.Len() && err == nil; i++ {
			var item *node
			if item, err = b.value(v.Index(i), false, depth+1, at.to(strconv.Itoa(i))); err == nil {
				n.box.items = append(n.box.items, item)
			}
		}
	case mapping:
		err = b.mapping(n, v, depth, at)
	default:
		err = b.structure(n, v, info, depth, at)
	}
	if err != nil {
		return nil, err
	}
	n.measure()
	for m := range n.members() {
		n.hides = n.hides || m.sensitive
	}
	for c := range n.children() {
		n.hides = n.hides || c.hides
		n.weak = n.weak || c.weak
	}
	if info.equal != nil {
		n.orig, n.weak = &origin{val: v, equal: info.equal, whole: info.blind}, true
	} else if info.blind {
		return nil, fail(at.pointer(), fmt.Errorf("%w: %s has no exported fields and no Equal method", ErrType, v.Type()))
	}
	return n, nil
}

func (b *builder) add(n *node, name string, sensitive bool, val *node, at *trail) error {
	m := member{name: name, quoted: quote(name), val: val, sensitive: sensitive}
	if b.left -= len(m.quoted) + 1; b.left < 0 {
		return fail(at.pointer(), b.lim.tooLarge("value"))
	}
	n.box.members = append(n.box.members, m)
	return nil
}

func (b *builder) structure(n *node, v reflect.Value, info *typeInfo, depth int, at *trail) error {
	for i := range info.fields {
		f := &info.fields[i]
		if f.omit {
			continue
		}
		fv, err := v.FieldByIndexErr(f.index)
		if err != nil {
			continue // in a nil embedded pointer
		}
		val, err := b.value(fv, f.quoted && numeric(f.typ), depth+1, at.to(f.name))
		if err == nil {
			err = b.add(n, f.name, f.sensitive, val, at)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (b *builder) mapping(n *node, v reflect.Value, depth int, at *trail) error {
	type entry struct {
		name string
		val  reflect.Value
	}
	entries := make([]entry, 0, min(v.Len(), b.left))
	for key, val := range v.Seq2() {
		if len(entries) == b.left {
			return fail(at.pointer(), b.lim.tooLarge("value"))
		}
		name, err := keyName(key)
		if err != nil {
			return fail(at.pointer(), err)
		}
		entries = append(entries, entry{name, val})
	}
	slices.SortFunc(entries, func(a, b entry) int { return cmp.Compare(a.name, b.name) })
	for i, e := range entries {
		if i > 0 && e.name == entries[i-1].name {
			return fail(at.pointer(), fmt.Errorf("%w: two map keys have the same name", ErrType))
		}
		val, err := b.value(e.val, false, depth+1, at.to(e.name))
		if err == nil {
			err = b.add(n, e.name, false, val, at)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// keyName returns the name of the JSON member for a map key.
func keyName(key reflect.Value) (string, error) {
	if key.Kind() == reflect.String && infoOf(key.Type()).class == basic {
		return string(bytes.ToValidUTF8([]byte(key.String()), []byte("\ufffd"))), nil
	}
	raw, err := json.Marshal(key.Interface(), marshalOptions, json.StringifyNumbers(true))
	if err != nil {
		return "", &refusal{"cannot encode a map key of type " + key.Type().String(), err}
	}
	if jsontext.Value(raw).Kind() != str {
		return "", fmt.Errorf("%w: a map key of type %s is not a JSON string", ErrType, key.Type())
	}
	name, _ := jsontext.AppendUnquote(nil, raw)
	return string(name), nil
}

func (b *builder) opaque(v reflect.Value, info *typeInfo, at *trail) (*node, error) {
	raw, err := json.Marshal(v.Interface(), marshalOptions)
	if err != nil {
		return nil, fail(at.pointer(), &refusal{"cannot encode " + v.Type().String(), err})
	}
	if b.left -= len(raw); b.left < 0 {
		return nil, fail(at.pointer(), b.lim.tooLarge("value"))
	}
	n, err := parse(raw, b.lim, ErrType)
	if err != nil {
		e := err.(*Error)
		return nil, fail(at.pointer()+e.Path, e.Err)
	}
	switch {
	case v.Type() == timeType:
		t := v.Interface().(time.Time)
		n.orig = &origin{val: v, equal: info.equal, whole: true, key: t.UTC().Format(time.RFC3339Nano)}
	case info.equal != nil:
		n.orig, n.weak = &origin{val: v, equal: info.equal, whole: true}, true
	case maskable(v, n):
		n.orig, n.weak = &origin{val: v, equal: sameScalar, whole: true}, true
	}
	return n, nil
}

// maskable reports whether v is a scalar that encodes itself, perhaps as the
// same text whatever its value, as a type that masks a secret does. Such
// values are compared directly. Byte slices that hold JSON are not among them.
func maskable(v reflect.Value, n *node) bool {
	switch k := v.Kind(); k {
	case reflect.Slice:
		return v.Type().Elem().Kind() == reflect.Uint8 && v.Type() != valueType && n.kind == str
	default:
		return reflect.Bool <= k && k <= reflect.Complex128 || k == reflect.String
	}
}

func sameScalar(a, b reflect.Value) bool {
	if a.Kind() == reflect.Slice {
		return bytes.Equal(a.Bytes(), b.Bytes())
	}
	return a.Equal(b)
}

func basicText(v reflect.Value, quoted bool) (string, jsontext.Kind) {
	var text string
	switch k := v.Kind(); {
	case k == reflect.String:
		return quote(v.String()), str
	case k == reflect.Bool:
		if v.Bool() {
			return "true", jsontext.KindTrue
		}
		return "false", jsontext.KindFalse
	case v.CanInt():
		text = strconv.FormatInt(v.Int(), 10)
	case v.CanUint():
		text = strconv.FormatUint(v.Uint(), 10)
	default:
		f := v.Float()
		switch {
		case math.IsNaN(f):
			return `"NaN"`, str
		case math.IsInf(f, 1):
			return `"Infinity"`, str
		case math.IsInf(f, -1):
			return `"-Infinity"`, str
		}
		text = string(jsontext.AppendFloat(nil, f, v.Type().Bits()))
	}
	if quoted {
		return `"` + text + `"`, str
	}
	return text, number
}
