package delta

import (
	"encoding"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// class says how the values of a Go type are read and written as JSON.
type class uint8

const (
	unsupported class = iota
	basic             // bool, numbers, string
	opaque            // left to encoding/json/v2
	structure
	list
	mapping
	pointer
	dynamic // an interface
)

// typeInfo is what this package knows about a Go type. It is immutable.
type typeInfo struct {
	class class
	// equal calls the type's Equal method, or is nil.
	equal  func(a, b reflect.Value) bool
	fields []field // of a structure, in JSON order
	byName map[string]*field
	blind  bool  // a structure without a visible field
	err    error // why a structure cannot be used
}

// field is a struct field that is a member of the JSON object.
type field struct {
	name      string
	index     []int
	typ       reflect.Type
	quoted    bool // the number is a JSON string
	omit      bool // not compared
	sensitive bool // compared, but its value is not shown
	hidden    bool // json:"-" but compared
	tagged    bool // the name comes from a tag
}

var (
	types        sync.Map // reflect.Type to *typeInfo; a cache
	timeType     = reflect.TypeFor[time.Time]()
	durationType = reflect.TypeFor[time.Duration]()
	valueType    = reflect.TypeFor[jsontext.Value]()
	customTypes  = []reflect.Type{
		reflect.TypeFor[json.Marshaler](), reflect.TypeFor[json.MarshalerTo](),
		reflect.TypeFor[json.Unmarshaler](), reflect.TypeFor[json.UnmarshalerFrom](),
		reflect.TypeFor[encoding.TextMarshaler](), reflect.TypeFor[encoding.TextAppender](),
		reflect.TypeFor[encoding.TextUnmarshaler](),
	}
)

func infoOf(t reflect.Type) *typeInfo {
	if info, ok := types.Load(t); ok {
		return info.(*typeInfo)
	}
	info := &typeInfo{class: classOf(t), equal: equalMethod(t)}
	if info.class == structure {
		info.fields, info.err = fieldsOf(t)
		info.blind = len(info.fields) == 0 && t.NumField() > 0 && !hasTag(t)
		info.byName = make(map[string]*field, len(info.fields))
		for i := range info.fields {
			info.byName[info.fields[i].name] = &info.fields[i]
		}
	}
	actual, _ := types.LoadOrStore(t, info)
	return actual.(*typeInfo)
}

// hasTag reports whether a json or delta tag says that the lack of visible
// fields is intended.
func hasTag(t reflect.Type) bool {
	for f := range t.Fields() {
		if f.Tag.Get("json") != "" || f.Tag.Get("delta") != "" {
			return true
		}
	}
	return false
}

func classOf(t reflect.Type) class {
	switch t.Kind() {
	case reflect.Pointer:
		if t.Name() == "" {
			return pointer // methods are those of what it points to
		}
	case reflect.Interface:
		return dynamic
	}
	for _, custom := range customTypes {
		if t.Implements(custom) || reflect.PointerTo(t).Implements(custom) {
			return opaque
		}
	}
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Float32, reflect.Float64,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if t == durationType {
			return opaque
		}
		return basic
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return opaque // base64
		}
		return list
	case reflect.Map:
		return mapping
	case reflect.Struct:
		return structure
	case reflect.Pointer:
		return pointer
	}
	return unsupported
}

// equalMethod returns a function calling the method Equal(T) bool of T or *T,
// or nil if there is none. The parameter may also be *T or an interface.
func equalMethod(t reflect.Type) func(a, b reflect.Value) bool {
	if k := t.Kind(); k == reflect.Interface || k == reflect.Pointer {
		return nil // the elements decide
	}
	ptr := reflect.PointerTo(t)
	m, ok := ptr.MethodByName("Equal")
	if !ok || m.Type.NumIn() != 2 || m.Type.NumOut() != 1 || m.Type.Out(0).Kind() != reflect.Bool || m.Type.IsVariadic() {
		return nil
	}
	byValue := t.AssignableTo(m.Type.In(1))
	if !byValue && !ptr.AssignableTo(m.Type.In(1)) {
		return nil
	}
	return func(a, b reflect.Value) bool {
		arg := addressable(b)
		if byValue {
			arg = arg.Elem()
		}
		return m.Func.Call([]reflect.Value{addressable(a), arg})[0].Bool()
	}
}

// addressable returns a pointer to v, or to a copy of it.
func addressable(v reflect.Value) reflect.Value {
	if v.CanAddr() {
		return v.Addr()
	}
	p := reflect.New(v.Type())
	p.Elem().Set(v)
	return p
}

// fieldsOf lists the members of the JSON object a struct encodes as. It
// follows encoding/json: breadth first through embedded structs, where the
// shallowest field of a name wins, then a tagged one, then none. Unlike
// encoding/json it reports tags it does not understand.
func fieldsOf(root reflect.Type) ([]field, error) {
	type embedded struct {
		typ             reflect.Type
		index           []int
		omit, sensitive bool
		deeper          bool // whether to follow its embedded structs
	}
	queue := []embedded{{typ: root, deeper: true}}
	seen := map[reflect.Type]bool{root: true}
	var all []field
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		names := map[string]bool{}
		for i := range s.typ.NumField() {
			sf := s.typ.Field(i)
			f, embed, err := fieldOf(sf)
			if err != nil {
				return nil, fmt.Errorf("%w: field %s of %s: %w", ErrType, sf.Name, s.typ, err)
			}
			if f == nil {
				continue
			}
			f.index = append(slices.Clip(slices.Clone(s.index)), i)
			f.omit = f.omit || s.omit
			f.sensitive = f.sensitive || s.sensitive
			if embed {
				t := sf.Type
				if t.Kind() == reflect.Pointer {
					t = t.Elem()
				}
				if s.deeper {
					queue = append(queue, embedded{t, f.index, f.omit, f.sensitive, !seen[t]})
				}
				seen[t] = true
				continue
			}
			if names[f.name] {
				return nil, fmt.Errorf("%w: two fields of %s are called %q", ErrType, s.typ, f.name)
			}
			names[f.name] = true
			all = append(all, *f)
		}
	}
	byName := map[string][]field{}
	for _, f := range all {
		byName[f.name] = append(byName[f.name], f)
	}
	fields := slices.DeleteFunc(all, func(f field) bool {
		rank := func(f field) int { // lower wins
			if f.tagged {
				return 2 * len(f.index)
			}
			return 2*len(f.index) + 1
		}
		for _, o := range byName[f.name] {
			if !slices.Equal(o.index, f.index) && rank(o) <= rank(f) {
				return true
			}
		}
		return false
	})
	slices.SortFunc(fields, func(a, b field) int { return slices.Compare(a.index, b.index) })
	return fields, nil
}

// fieldOf reads the tags of a field. It returns nil for one that is not part
// of the JSON object, and embed for one whose own fields are.
func fieldOf(sf reflect.StructField) (f *field, embed bool, err error) {
	f = &field{name: sf.Name, typ: sf.Type}
	tag, tagged := sf.Tag.Lookup("delta")
	switch tag {
	case "":
	case "-":
		f.omit = true
	case "sensitive":
		f.sensitive = true
	default:
		return nil, false, fmt.Errorf("unknown delta tag %q", tag)
	}
	jsonTag := sf.Tag.Get("json")
	if jsonTag == "-" {
		// Keep a field that JSON hides only if its change is to be reported.
		if !f.sensitive {
			return nil, false, nil
		}
		f.hidden = true
	}
	elem := sf.Type
	if elem.Kind() == reflect.Pointer && elem.Name() == "" {
		elem = elem.Elem()
	}
	isStruct := elem.Kind() == reflect.Struct
	if promotes := sf.Anonymous && isStruct && !f.hidden; !sf.IsExported() && !promotes {
		if tagged && tag != "-" {
			return nil, false, errors.New("an unexported field cannot be compared")
		}
		return nil, false, nil
	}
	if f.hidden {
		return f, false, nil
	}
	if strings.ContainsAny(jsonTag, "'\"`\\") {
		return nil, false, errors.New("quoted names in json tags are not supported")
	}
	name, options, _ := strings.Cut(jsonTag, ",")
	if name != "" {
		f.name, f.tagged = name, true
	}
	for option := range strings.SplitSeq(options, ",") {
		switch option {
		case "string":
			f.quoted = true
		case "embed":
			if !isStruct {
				return nil, false, errors.New("the embed option is supported for structs only")
			}
			return f, true, nil
		}
	}
	return f, sf.Anonymous && isStruct && !f.tagged, nil
}

// numeric reports whether t, or what it points to, is a number, to which
// the string option of a json tag applies.
func numeric(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return reflect.Int <= t.Kind() && t.Kind() <= reflect.Float64
}

// encoding of the types that encoding/json/v2 has no default for.
var (
	marshalOptions = json.JoinOptions(
		jsontext.AllowInvalidUTF8(true),
		json.Deterministic(true),
		json.WithMarshalers(json.MarshalToFunc(func(enc *jsontext.Encoder, d time.Duration) error {
			return enc.WriteToken(jsontext.String(d.String()))
		})),
	)
	unmarshalOptions = json.JoinOptions(
		json.RejectUnknownMembers(true),
		json.WithUnmarshalers(json.JoinUnmarshalers(
			json.UnmarshalFromFunc(unmarshalDuration),
			json.UnmarshalFromFunc(unmarshalNumber),
		)),
	)
)
