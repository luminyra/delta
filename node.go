package delta

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"strconv"
	"strings"
)

// node is a JSON value. Scalars keep their text: numbers as written, so that
// no precision is lost, and strings in the quoted form AppendQuote gives, so
// that equal strings have equal text.
type node struct {
	text string
	box  *box // for arrays and objects
	// orig is the Go value of a node whose type decides on equality.
	orig *origin
	// owner is the container an editor put the node in; see editor.own.
	owner *box
	kind  jsontext.Kind
	// shared marks a node that is in more than one place.
	shared bool
	// hides marks a node that contains sensitive members.
	hides bool
	// weak marks a node that contains an orig, whose hash says too little.
	weak bool
}

// box holds the contents of an array or an object.
type box struct {
	items   []*node  // of an array
	members []member // of an object; a nil val marks a removed member
	// index finds members by name once there have been enough searches. It
	// is shared by clones and not changed, so it may point to members that
	// have been removed; extra finds those added since.
	index  map[string]int
	extra  map[string]int
	probes int // searches made without an index
	dead   int // removed members
	size   int // bytes of compact JSON
	height int // levels of nesting, 1 for a flat container; 0 if unknown
	hash   uint64
	lent   bool // a clone, whose children are also elsewhere unless it owns them
}

type member struct {
	name      string
	quoted    string
	val       *node
	sensitive bool
}

const (
	null    = jsontext.KindNull
	str     = jsontext.KindString
	number  = jsontext.KindNumber
	object  = jsontext.KindBeginObject
	array   = jsontext.KindBeginArray
	indexAt = 8 // searches of an object before an index pays
)

func newObject() *node { return &node{kind: object, box: &box{size: 2, height: 1}} }

func nullNode() *node { return &node{kind: null, text: "null"} }

func quote(s string) string {
	b, _ := jsontext.AppendQuote(nil, s) // invalid UTF-8 becomes U+FFFD
	return string(b)
}

// parse reads one JSON value. Errors wrap malformed, or ErrLimit.
func parse(data []byte, lim limits, malformed error) (*node, error) {
	if len(data) > lim.bytes {
		return nil, fail("", lim.tooLarge(inputName(malformed)))
	}
	p := parser{src: string(data), dec: jsontext.NewDecoder(bytes.NewReader(data)), lim: lim}
	n, err := p.value(1)
	if err == nil {
		if _, err = p.dec.ReadToken(); err == io.EOF {
			return n, nil
		} else if err == nil {
			err = errors.New("more than one JSON value")
		}
	}
	if errors.Is(err, ErrLimit) {
		return nil, fail(p.dec.StackPointer(), err)
	}
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	if se, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		return nil, fail(se.JSONPointer, fmt.Errorf("%w: %w (byte %d)", malformed, se.Err, se.ByteOffset))
	}
	return nil, fail("", fmt.Errorf("%w: %w", malformed, err))
}

func inputName(malformed error) string {
	if malformed == ErrPatch {
		return "patch"
	}
	return "document"
}

type parser struct {
	src  string
	dec  *jsontext.Decoder
	lim  limits
	slab []node
}

func (p *parser) node(kind jsontext.Kind) *node {
	if len(p.slab) == 0 {
		p.slab = make([]node, min(64, 1+len(p.src)/8))
	}
	n := &p.slab[0]
	p.slab = p.slab[1:]
	n.kind = kind
	return n
}

// scalar reads a scalar or an object name and returns its text.
func (p *parser) scalar() (string, jsontext.Kind, error) {
	raw, err := p.dec.ReadValue()
	if err != nil {
		return "", 0, err
	}
	end := int(p.dec.InputOffset())
	text, kind := p.src[end-len(raw):end], raw.Kind()
	switch {
	case kind == str && strings.IndexByte(text, '\\') >= 0:
		s, _ := jsontext.AppendUnquote(nil, text) // the decoder has checked it
		b, _ := jsontext.AppendQuote(nil, s)
		text = string(b)
	case kind == number && !exponentOK(text):
		return "", 0, fmt.Errorf("%w: number with a huge exponent", ErrLimit)
	}
	return text, kind, nil
}

func (p *parser) value(depth int) (*node, error) {
	kind := p.dec.PeekKind()
	if kind != object && kind != array {
		text, kind, err := p.scalar()
		if err != nil {
			return nil, err
		}
		n := p.node(kind)
		n.text = text
		return n, nil
	}
	if depth > p.lim.depth {
		return nil, p.lim.tooDeep()
	}
	if _, err := p.dec.ReadToken(); err != nil {
		return nil, err
	}
	n := p.node(kind)
	n.box = &box{}
	for {
		switch p.dec.PeekKind() {
		case jsontext.KindEndObject, jsontext.KindEndArray:
			if _, err := p.dec.ReadToken(); err != nil {
				return nil, err
			}
			n.measure()
			return n, nil
		}
		var m member
		if kind == object {
			var err error
			if m.quoted, _, err = p.scalar(); err != nil {
				return nil, err
			}
			m.name = unquote(m.quoted)
		}
		val, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		if kind == object {
			m.val = val
			n.box.members = append(n.box.members, m)
		} else {
			n.box.items = append(n.box.items, val)
		}
	}
}

func unquote(quoted string) string {
	if strings.IndexByte(quoted, '\\') < 0 {
		return quoted[1 : len(quoted)-1]
	}
	b, _ := jsontext.AppendUnquote(nil, quoted)
	return string(b)
}

func (n *node) size() int {
	if n.box == nil {
		return len(n.text)
	}
	return n.box.size
}

// height returns how many levels of arrays and objects n has.
func (n *node) height() int {
	if n.box == nil {
		return 0
	}
	if n.box.height == 0 {
		h := 0
		for c := range n.children() {
			h = max(h, c.height())
		}
		n.box.height = h + 1
	}
	return n.box.height
}

// measure computes the size and height of a container from its children.
func (n *node) measure() {
	size, count := 2, 0
	for i := range n.box.members {
		if m := &n.box.members[i]; m.val != nil {
			size += m.size()
			count++
		}
	}
	for _, c := range n.box.items {
		size += c.size()
		count++
	}
	n.box.size = size + max(count-1, 0)
	n.box.height = 0
	n.height()
}

func (m *member) size() int { return len(m.quoted) + 1 + m.val.size() }

// len returns the number of elements or members.
func (n *node) len() int { return len(n.box.items) + len(n.box.members) - n.box.dead }

// members iterates over the members of an object, or over none.
func (n *node) members() iter.Seq[*member] {
	return func(yield func(*member) bool) {
		if n.box == nil {
			return
		}
		for i := range n.box.members {
			if m := &n.box.members[i]; m.val != nil && !yield(m) {
				return
			}
		}
	}
}

func (n *node) children() iter.Seq[*node] {
	return func(yield func(*node) bool) {
		for _, c := range n.box.items {
			if !yield(c) {
				return
			}
		}
		for m := range n.members() {
			if !yield(m.val) {
				return
			}
		}
	}
}

// member returns the member called name, or nil. The pointer is valid until
// a member is added.
func (n *node) member(name string) *member {
	b := n.box
	if b.index == nil {
		if b.probes++; b.probes <= indexAt || len(b.members) <= indexAt {
			for i := range b.members {
				if m := &b.members[i]; m.name == name && m.val != nil {
					return m
				}
			}
			return nil
		}
		b.buildIndex()
	}
	i, ok := b.extra[name]
	if !ok {
		i, ok = b.index[name]
	}
	if ok && b.members[i].val != nil {
		return &b.members[i]
	}
	return nil
}

func (b *box) buildIndex() {
	b.index = make(map[string]int, len(b.members)-b.dead)
	for i := range b.members {
		if b.members[i].val != nil {
			b.index[b.members[i].name] = i
		}
	}
}

// set replaces or adds a member and keeps the size right.
func (n *node) set(name, quoted string, val *node) {
	if m := n.member(name); m != nil {
		n.box.size += val.size() - m.val.size()
		m.val = val
		return
	}
	m := member{name: name, quoted: quoted, val: val}
	if n.len() > 0 {
		n.box.size++
	}
	n.box.size += m.size()
	if n.box.index != nil {
		if n.box.extra == nil {
			n.box.extra = map[string]int{}
		}
		n.box.extra[name] = len(n.box.members)
	}
	n.box.members = append(n.box.members, m)
}

// unset removes the member called name and returns its value, or nil.
func (n *node) unset(name string) *node {
	m := n.member(name)
	if m == nil {
		return nil
	}
	b := n.box
	b.size -= m.size()
	if n.len() > 1 {
		b.size--
	}
	val := m.val
	*m = member{}
	b.dead++
	if b.dead > len(b.members)/2 {
		live := make([]member, 0, len(b.members)-b.dead)
		for m := range n.members() {
			live = append(live, *m)
		}
		b.members, b.dead, b.index, b.extra, b.probes = live, 0, nil, nil, 0
	}
	return val
}

// clone copies a container without its descendants, which the two then share.
// It does not touch them, so a clone costs little more than copying memory.
func (n *node) clone(owner *box) *node {
	c := *n
	c.shared, c.owner = false, owner
	b := box{size: n.box.size, height: n.box.height, lent: true}
	if n.kind == array {
		b.items = append(make([]*node, 0, len(n.box.items)+1), n.box.items...)
	} else {
		if n.box.index == nil && len(n.box.members) > 8*indexAt {
			n.box.buildIndex() // once, for this and all later clones
		}
		b.members = append(make([]member, 0, len(n.box.members)+1), n.box.members...)
		b.index, b.extra, b.dead = n.box.index, maps.Clone(n.box.extra), n.box.dead
	}
	c.box = &b
	return &c
}

func (n *node) encode() jsontext.Value { return n.append(make([]byte, 0, n.size())) }

// append appends the compact JSON of n, leaving out sensitive members.
func (n *node) append(b []byte) []byte {
	switch n.kind {
	case object:
		b = append(b, '{')
		first := true
		for m := range n.members() {
			if m.sensitive {
				continue
			}
			if !first {
				b = append(b, ',')
			}
			first = false
			b = append(b, m.quoted...)
			b = append(b, ':')
			b = m.val.append(b)
		}
		return append(b, '}')
	case array:
		b = append(b, '[')
		for i, c := range n.box.items {
			if i > 0 {
				b = append(b, ',')
			}
			b = c.append(b)
		}
		return append(b, ']')
	}
	return append(b, n.text...)
}

// lookup returns the node at path, or nil.
func (n *node) lookup(path jsontext.Pointer) *node {
	for token := range path.Tokens() {
		if n = n.child(token); n == nil {
			return nil
		}
	}
	return n
}

func (n *node) child(token string) *node {
	switch n.kind {
	case object:
		if m := n.member(token); m != nil {
			return m.val
		}
	case array:
		if i, ok := arrayIndex(token); ok && i < len(n.box.items) {
			return n.box.items[i]
		}
	}
	return nil
}

// arrayIndex parses an array index as RFC 6901 writes it: digits without a
// leading zero.
func arrayIndex(token string) (int, bool) {
	if token == "" || len(token) > 18 || len(token) > 1 && token[0] == '0' {
		return 0, false
	}
	i := 0
	for _, c := range []byte(token) {
		if c < '0' || c > '9' {
			return 0, false
		}
		i = i*10 + int(c-'0')
	}
	return i, true
}

// equal reports whether a and b are the same JSON value as RFC 6902 defines
// it: objects regardless of order, numbers by value.
func equal(a, b *node) bool {
	if a == b {
		return true
	}
	if a.orig != nil && b.orig != nil && a.orig.val.Type() == b.orig.val.Type() {
		return a.orig.equal(a.orig.val, b.orig.val)
	}
	if a.kind != b.kind {
		return false
	}
	switch a.kind {
	case object:
		if a.len() != b.len() {
			return false
		}
		for m := range a.members() {
			if o := b.member(m.name); o == nil || !equal(m.val, o.val) {
				return false
			}
		}
		return true
	case array:
		if len(a.box.items) != len(b.box.items) {
			return false
		}
		for i := range a.box.items {
			if !equal(a.box.items[i], b.box.items[i]) {
				return false
			}
		}
		return true
	case number:
		return a.text == b.text || decimalOf(a.text) == decimalOf(b.text)
	}
	return a.text == b.text
}

// decimal is the value of a number: digits × 10^exp, where digits has no
// leading or trailing zeros. Zero has no digits.
type decimal struct {
	neg    bool
	digits string
	exp    int64
}

func decimalOf(text string) decimal {
	mantissa, e := text, ""
	if i := exponentAt(text); i >= 0 {
		mantissa, e = text[:i], text[i+1:]
	}
	exp, _ := strconv.ParseInt(e, 10, 64) // exponentOK has checked it
	digits, neg := strings.CutPrefix(mantissa, "-")
	if whole, frac, ok := strings.Cut(digits, "."); ok {
		digits = whole + frac
		exp -= int64(len(frac))
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return decimal{}
	}
	// A test may compare the same long number again and again: be quick.
	const zeros = "0000000000000000000000000000000000000000000000000000000000000000"
	trimmed := digits
	for strings.HasSuffix(trimmed, zeros) {
		trimmed = trimmed[:len(trimmed)-len(zeros)]
	}
	trimmed = strings.TrimRight(trimmed, "0")
	return decimal{neg, trimmed, exp + int64(len(digits)-len(trimmed))}
}

func exponentAt(number string) int {
	if i := strings.IndexByte(number, 'e'); i >= 0 {
		return i
	}
	return strings.IndexByte(number, 'E')
}

// exponentOK reports whether the exponent of a number leaves room for exact
// arithmetic on it.
func exponentOK(text string) bool {
	i := exponentAt(text)
	if i < 0 {
		return true
	}
	exp, err := strconv.ParseInt(text[i+1:], 10, 64)
	return err == nil && -1e18 <= exp && exp <= 1e18
}
