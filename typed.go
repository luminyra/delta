package delta

import (
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Merge applies a JSON Merge Patch (RFC 7396) to the struct dst points to.
// A member the patch does not mention keeps its value, null sets a field to its
// zero value or deletes a map entry, a nested object merges into the struct,
// map or JSON value there, and anything else replaces the value.
//
// allow lists the paths the caller may change, such as "/name" or
// "/address/city"; a path includes everything below it, and "" everything. The
// whole patch is checked against the list before any value is decoded, and a
// member outside it fails with [ErrNotAllowed], whether or not it would change
// anything and whether or not such a field exists. A path on the list that
// names no field of the struct is a mistake and fails with [ErrType].
//
// Members match fields by their exact JSON name. One that matches none fails
// with [ErrNotFound], and a value that does not fit its field with [ErrType].
// If Merge fails, dst is unchanged. If it succeeds, the pointers, maps and
// slices it changed have been replaced by copies, so a shallow copy of the
// struct made before still holds the old values and can be given to
// [Summarize]. A field that JSON does not see keeps its value unless what
// holds it is replaced, by null or as an element of an array.
//
// Durations are strings such as "1m30s". In an interface value, a number is a
// float64, or a json.Number if it is an integer that float64 cannot hold. A
// type that decodes itself merges through its JSON encoding.
//
// Setting "/address/city" creates the address if the pointer to it is nil.
// Allowing it does not allow replacing the address: null, an empty object, or
// an object in place of a scalar need "/address" itself.
func Merge[T any](dst *T, patch []byte, allow Paths, opts ...Option) error {
	if dst == nil {
		return fail("", fmt.Errorf("%w: nil destination", ErrType))
	}
	return mergeInto(reflect.ValueOf(dst).Elem(), patch, allow, limitsOf(opts))
}

func mergeInto(dst reflect.Value, patch []byte, allow Paths, lim limits) error {
	if infoOf(dst.Type()).class != structure {
		return fail("", fmt.Errorf("%w: %s is not a plain struct", ErrType, dst.Type()))
	}
	for _, path := range allow {
		if err := addresses(dst.Type(), path); err != nil {
			return fail(path, err)
		}
	}
	p, err := parse(patch, lim, ErrPatch)
	if err != nil {
		return err
	}
	if p.kind != object {
		return fail("", fmt.Errorf("%w: a struct can only be merged with an object", ErrPatch))
	}
	if p.len() == 0 {
		return nil
	}
	if err := allow.check(p, nil); err != nil {
		return err
	}
	m := merger{allow: allow, lim: lim}
	if err := m.merge(dst, p, false, allow.Cover(""), nil); err != nil {
		return err
	}
	for _, set := range m.sets {
		set()
	}
	return nil
}

// addresses fails if path cannot name a value inside a t.
func addresses(t reflect.Type, path jsontext.Pointer) error {
	if !path.IsValid() {
		return fmt.Errorf("%w: allowed path is not a JSON Pointer", ErrType)
	}
	for token := range path.Tokens() {
		for infoOf(t).class == pointer {
			t = t.Elem()
		}
		info := infoOf(t)
		switch info.class {
		case structure:
			if info.err != nil {
				return info.err
			}
			f := info.byName[token]
			if f == nil || f.hidden {
				return fmt.Errorf("%w: allowed path names no field of %s", ErrType, t)
			}
			t = f.typ
		case mapping:
			t = t.Elem()
		case opaque, dynamic:
			return nil // any JSON
		default:
			return fmt.Errorf("%w: allowed path leads into a %s", ErrType, t)
		}
	}
	return nil
}

// check fails if patch changes a path that is not covered.
func (p Paths) check(patch *node, at *trail) error {
	path := at.pointer()
	if p.Cover(path) {
		return nil
	}
	above := slices.ContainsFunc(p, func(allowed jsontext.Pointer) bool { return path.Contains(allowed) })
	if patch.kind != object || patch.len() == 0 || !above {
		return fail(path, ErrNotAllowed)
	}
	for m := range patch.members() {
		if err := p.check(m.val, at.to(m.name)); err != nil {
			return err
		}
	}
	return nil
}

// merger decodes a patch into values and collects the assignments, which are
// made only once everything has been decoded.
type merger struct {
	allow Paths
	lim   limits
	sets  []func()
}

func (m *merger) later(set func()) { m.sets = append(m.sets, set) }

func (m *merger) assign(dst, val reflect.Value) { m.later(func() { dst.Set(val) }) }

// merge applies p to dst, which is settable. covered says that the caller may
// change dst as a whole.
func (m *merger) merge(dst reflect.Value, p *node, quoted, covered bool, at *trail) error {
	if p.kind == null {
		m.later(dst.SetZero)
		return nil
	}
	if p.kind != object {
		val := reflect.New(dst.Type())
		if err := m.decode(val, p, quoted, at); err != nil {
			return err
		}
		m.assign(dst, val.Elem())
		return nil
	}
	info := infoOf(dst.Type())
	switch info.class {
	case pointer:
		val := copyOf(dst)
		m.assign(dst, val)
		return m.merge(val.Elem(), p, quoted, covered, at)
	case structure:
		return m.structure(dst, info, p, covered, at)
	case mapping:
		return m.mapping(dst, p, covered, at)
	}
	return m.json(dst, p, covered, at)
}

// copyOf returns a pointer to a copy of what p points to, or to a zero value.
func copyOf(p reflect.Value) reflect.Value {
	val := reflect.New(p.Type().Elem())
	if !p.IsNil() {
		val.Elem().Set(p.Elem())
	}
	return val.Convert(p.Type())
}

func (m *merger) structure(dst reflect.Value, info *typeInfo, p *node, covered bool, at *trail) error {
	if info.err != nil {
		return fail(at.pointer(), info.err)
	}
	var embedded map[string]reflect.Value // copies of embedded pointers
members:
	for member := range p.members() {
		path := at.to(member.name)
		f := info.byName[member.name]
		if f == nil || f.hidden {
			return fail(path.pointer(), fmt.Errorf("%w: unknown field", ErrNotFound))
		}
		v := dst
		for i, index := range f.index {
			if v.Kind() == reflect.Pointer {
				key := fmt.Sprint(f.index[:i])
				val, ok := embedded[key]
				if !ok {
					if v.IsNil() && member.val.kind == null {
						continue members // nothing to clear
					}
					if !v.CanSet() {
						return fail(path.pointer(), fmt.Errorf("%w: field of an embedded pointer to an unexported struct", ErrType))
					}
					val = copyOf(v)
					m.assign(v, val)
					if embedded == nil {
						embedded = map[string]reflect.Value{}
					}
					embedded[key] = val
				}
				v = val.Elem()
			}
			v = v.Field(index)
		}
		err := m.merge(v, member.val, f.quoted && numeric(f.typ), covered || m.allow.Cover(path.pointer()), path)
		if err != nil {
			return err
		}
	}
	return nil
}

func (m *merger) mapping(dst reflect.Value, p *node, covered bool, at *trail) error {
	t := dst.Type()
	val := reflect.MakeMapWithSize(t, dst.Len())
	for k, v := range dst.Seq2() {
		val.SetMapIndex(k, v)
	}
	seen := map[any]bool{}
	for member := range p.members() {
		path := at.to(member.name)
		key := reflect.New(t.Key())
		if infoOf(t.Key()).class == basic && t.Key().Kind() == reflect.String {
			key.Elem().SetString(member.name)
		} else {
			err := json.Unmarshal([]byte(member.quoted), key.Interface(), unmarshalOptions, json.StringifyNumbers(true))
			if err != nil {
				return fail(path.pointer(), &refusal{"not a map key of type " + t.Key().String(), err})
			}
			if !key.Elem().Comparable() {
				return fail(path.pointer(), fmt.Errorf("%w: a map key that cannot be compared", ErrType))
			}
			if k := key.Elem().Interface(); seen[k] {
				return fail(path.pointer(), fmt.Errorf("%w: two members name the same map key", ErrPatch))
			} else {
				seen[k] = true
			}
		}
		if member.val.kind == null {
			m.later(func() { val.SetMapIndex(key.Elem(), reflect.Value{}) })
			continue
		}
		elem := reflect.New(t.Elem()).Elem()
		if old := dst.MapIndex(key.Elem()); old.IsValid() {
			elem.Set(old)
		}
		if err := m.merge(elem, member.val, false, covered || m.allow.Cover(path.pointer()), path); err != nil {
			return err
		}
		m.later(func() { val.SetMapIndex(key.Elem(), elem) })
	}
	m.assign(dst, val)
	return nil
}

// json merges an object into a value that has a JSON encoding of its own, or
// is an interface.
func (m *merger) json(dst reflect.Value, p *node, covered bool, at *trail) error {
	var old *node
	if !dst.IsZero() {
		raw, err := json.Marshal(dst.Interface(), marshalOptions)
		if err != nil {
			return fail(at.pointer(), &refusal{"cannot encode " + dst.Type().String(), err})
		}
		if old, err = parse(raw, m.lim, ErrType); err != nil {
			e := err.(*Error)
			return fail(at.pointer()+e.Path, e.Err)
		}
	}
	if err := m.guard(old, p, covered, at); err != nil {
		return err
	}
	val := reflect.New(dst.Type())
	if err := m.decode(val, merge(old, p), false, at); err != nil {
		return err
	}
	m.assign(dst, val.Elem())
	return nil
}

// guard fails if merging p would put an object in place of another kind of
// value that the caller may only change inside.
func (m *merger) guard(old, p *node, covered bool, at *trail) error {
	if covered || old == nil || old.kind == null || p.kind != object || m.allow.Cover(at.pointer()) {
		return nil
	}
	if old.kind != object {
		return fail(at.pointer(), fmt.Errorf("%w: it would replace a value that is not an object", ErrNotAllowed))
	}
	for member := range p.members() {
		if o := old.member(member.name); o != nil {
			if err := m.guard(o.val, member.val, false, at.to(member.name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// decode decodes n into the new value ptr points to.
func (m *merger) decode(ptr reflect.Value, n *node, quoted bool, at *trail) error {
	if n.size() > m.lim.bytes {
		return fail(at.pointer(), m.lim.tooLarge("value"))
	}
	err := json.Unmarshal(n.encode(), ptr.Interface(), unmarshalOptions, json.StringifyNumbers(quoted))
	if err == nil {
		return nil
	}
	path, t := at.pointer(), ptr.Type().Elem()
	if se, ok := errors.AsType[*json.SemanticError](err); ok {
		path += se.JSONPointer
		if se.GoType != nil {
			t = se.GoType
		}
		if errors.Is(err, json.ErrUnknownName) {
			return fail(path, fmt.Errorf("%w: unknown field", ErrNotFound))
		}
	}
	return fail(path, &refusal{"cannot decode the value as " + t.String(), err})
}

func unmarshalDuration(dec *jsontext.Decoder, d *time.Duration) error {
	if dec.PeekKind() == null {
		*d = 0
		return dec.SkipValue()
	}
	var s string
	if err := json.UnmarshalDecode(dec, &s); err != nil {
		return err
	}
	parsed, err := time.ParseDuration(s)
	*d = parsed
	return err
}

// unmarshalNumber decodes a number into an interface without changing an
// integer.
func unmarshalNumber(dec *jsontext.Decoder, v *any) error {
	if dec.PeekKind() != number {
		return errors.ErrUnsupported
	}
	raw, err := dec.ReadValue()
	if err != nil {
		return err
	}
	text := string(raw)
	f, err := strconv.ParseFloat(text, 64)
	integer := !strings.ContainsAny(text, ".eE")
	if err != nil || integer && strconv.FormatFloat(f, 'f', 0, 64) != text {
		*v = jsonv1.Number(text)
		return nil
	}
	*v = f
	return nil
}
