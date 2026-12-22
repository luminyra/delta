package delta

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// This file holds slow and simple implementations to compare with. A value is
// nil, bool, string, num, []any or map[string]any, and is never modified.

type num string

func (n num) rat() *big.Rat {
	r, ok := new(big.Rat).SetString(string(n))
	if !ok {
		panic("bad number " + string(n))
	}
	return r
}

func refParse(t testing.TB, data []byte) any {
	t.Helper()
	dec := jsontext.NewDecoder(strings.NewReader(string(data)))
	v, err := refValue(dec)
	if err != nil {
		t.Fatalf("reference cannot parse %s: %v", data, err)
	}
	return v
}

func refValue(dec *jsontext.Decoder) (any, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case 'n':
		return nil, nil
	case 't', 'f':
		return tok.Bool(), nil
	case '"':
		return tok.String(), nil
	case '0':
		return num(tok.String()), nil
	case '[':
		list := []any{}
		for dec.PeekKind() != ']' {
			v, err := refValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err = dec.ReadToken()
		return list, err
	}
	obj := map[string]any{}
	for dec.PeekKind() != '}' {
		name, err := dec.ReadToken()
		if err != nil {
			return nil, err
		}
		key := name.String()
		if obj[key], err = refValue(dec); err != nil {
			return nil, err
		}
	}
	_, err = dec.ReadToken()
	return obj, err
}

func refEqual(a, b any) bool {
	switch a := a.(type) {
	case num:
		b, ok := b.(num)
		return ok && a.rat().Cmp(b.rat()) == 0
	case []any:
		b, ok := b.([]any)
		return ok && slices.EqualFunc(a, b, refEqual)
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if w, ok := b[k]; !ok || !refEqual(v, w) {
				return false
			}
		}
		return true
	}
	switch b.(type) {
	case []any, map[string]any:
		return false
	}
	return a == b
}

func refMerge(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	out := map[string]any{}
	if t, ok := target.(map[string]any); ok {
		maps.Copy(out, t)
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = refMerge(out[k], v)
		}
	}
	return out
}

func refTokens(p jsontext.Pointer) []string {
	if p == "" {
		return nil
	}
	tokens := strings.Split(string(p)[1:], "/")
	for i, t := range tokens {
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return tokens
}

var errRef = errors.New("reference: failed")

func refIndex(token string, n int) (int, error) {
	i, err := strconv.Atoi(token)
	if err != nil || strconv.Itoa(i) != token || i < 0 || i >= n {
		return 0, errRef
	}
	return i, nil
}

func refGet(doc any, path []string) (any, error) {
	for _, token := range path {
		switch d := doc.(type) {
		case map[string]any:
			v, ok := d[token]
			if !ok {
				return nil, errRef
			}
			doc = v
		case []any:
			i, err := refIndex(token, len(d))
			if err != nil {
				return nil, err
			}
			doc = d[i]
		default:
			return nil, errRef
		}
	}
	return doc, nil
}

// refEdit returns doc with the value at path added, replaced or removed.
func refEdit(doc any, path []string, op Op, val any) (any, error) {
	if len(path) == 0 {
		return val, nil
	}
	token, rest := path[0], path[1:]
	switch d := doc.(type) {
	case map[string]any:
		old, ok := d[token]
		if !ok && (len(rest) > 0 || op != Add) {
			return nil, errRef
		}
		out := map[string]any{}
		maps.Copy(out, d)
		if len(rest) == 0 && op == Remove {
			delete(out, token)
			return out, nil
		}
		v, err := refEdit(old, rest, op, val)
		out[token] = v
		return out, err
	case []any:
		if len(rest) == 0 && op == Add {
			i := len(d)
			if token != "-" {
				var err error
				if i, err = refIndex(token, len(d)+1); err != nil {
					return nil, err
				}
			}
			return slices.Concat(d[:i], []any{val}, d[i:]), nil
		}
		i, err := refIndex(token, len(d))
		if err != nil {
			return nil, err
		}
		if len(rest) == 0 && op == Remove {
			return slices.Concat(d[:i], d[i+1:]), nil
		}
		v, err := refEdit(d[i], rest, op, val)
		return slices.Concat(d[:i], []any{v}, d[i+1:]), err
	}
	return nil, errRef
}

func refApply(t testing.TB, doc any, p Patch) (any, error) {
	for _, o := range p {
		path, from := refTokens(o.Path), refTokens(o.From)
		var val any
		var err error
		if o.Op.hasFrom() {
			val, err = refGet(doc, from)
		} else if o.Op.hasValue() {
			val = refParse(t, o.Value)
		}
		if err != nil {
			return nil, err
		}
		op := o.Op
		switch op {
		case Test:
			got, err := refGet(doc, path)
			if err != nil || !refEqual(got, val) {
				return nil, errRef
			}
			continue
		case Move:
			if len(from) == 0 {
				continue // "" to "", the only valid move of the root
			}
			if doc, err = refEdit(doc, from, Remove, nil); err != nil {
				return nil, err
			}
			op = Add
		case Copy:
			op = Add
		}
		if doc, err = refEdit(doc, path, op, val); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

// refLCS returns the length of a longest common subsequence.
func refLCS(a, b []byte) int {
	row := make([]int, len(b)+1)
	for i := range a {
		diagonal := 0
		for j := range b {
			above := row[j+1]
			if a[i] == b[j] {
				row[j+1] = diagonal + 1
			} else {
				row[j+1] = max(above, row[j])
			}
			diagonal = above
		}
	}
	return row[len(b)]
}

var (
	genNames   = []string{"a", "b", "c", "", "a/b", "m~n", "-", "0", "1", "é\"\\", "x\ty"}
	genScalars = []string{
		"null", "true", "false", `""`, `"a"`, `"\u0061"`, `"<é\n>"`, "0", "-0", "1", "1.0", "10e-1", "2",
		"9007199254740993", "9007199254740992", "12345678901234567890123", "1e400", "0.1", "0.10",
	}
)

// genJSON returns a random JSON document. The same few names and scalars make
// for documents that have much in common.
func genJSON(r *rand.Rand, depth int) string {
	k := r.IntN(10)
	if depth <= 0 || k < 4 {
		return genScalars[r.IntN(len(genScalars))]
	}
	var parts []string
	if k < 7 {
		for range r.IntN(6) {
			parts = append(parts, genJSON(r, depth-1))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	for _, i := range r.Perm(len(genNames))[:r.IntN(5)] {
		parts = append(parts, quote(genNames[i])+": "+genJSON(r, depth-1))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// genPatch returns operations that mostly apply to doc.
func genPatch(t testing.TB, r *rand.Rand, doc any) Patch {
	var p Patch
	for range 1 + r.IntN(12) {
		paths := refPaths(r, doc)
		pick := func() jsontext.Pointer { return paths[r.IntN(len(paths))] }
		o := Operation{Op: []Op{Add, Add, Remove, Replace, Move, Copy, Copy, Test}[r.IntN(8)], Path: pick()}
		if o.Op.hasFrom() {
			o.From = pick()
		}
		if o.Op.hasValue() {
			o.Value = jsontext.Value(genJSON(r, 2))
		}
		if o.check() != nil {
			continue
		}
		next, err := refApply(t, doc, Patch{o})
		if err == nil {
			doc = next
		} else if r.IntN(30) > 0 {
			continue
		}
		p = append(p, o)
		if text := fmt.Sprint(doc); err != nil || len(text) > 10_000 {
			break
		}
	}
	return p
}

// refPaths lists the paths in doc and some that are not.
func refPaths(r *rand.Rand, doc any) []jsontext.Pointer {
	var paths []jsontext.Pointer
	var walk func(v any, at jsontext.Pointer)
	walk = func(v any, at jsontext.Pointer) {
		paths = append(paths, at)
		switch v := v.(type) {
		case map[string]any:
			for _, k := range genNames[:4] {
				paths = append(paths, at.AppendToken(k))
			}
			for k, c := range v {
				walk(c, at.AppendToken(k))
			}
		case []any:
			paths = append(paths, at+"/-", at+jsontext.Pointer(fmt.Sprint("/", len(v))))
			for i, c := range v {
				walk(c, at+jsontext.Pointer(fmt.Sprint("/", i)))
			}
		}
	}
	walk(doc, "")
	slices.Sort(paths) // the map order must not matter
	return paths
}
