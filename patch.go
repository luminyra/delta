package delta

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
)

// Op names what an [Operation] does.
type Op string

// The operations of RFC 6902.
const (
	// Add sets an object member, inserts an array element, or replaces the
	// whole document.
	Add Op = "add"
	// Remove deletes an existing value.
	Remove Op = "remove"
	// Replace sets an existing value.
	Replace Op = "replace"
	// Move removes the value at From and adds it at Path.
	Move Op = "move"
	// Copy adds the value at From at Path.
	Copy Op = "copy"
	// Test fails the patch unless the value at Path equals Value.
	Test Op = "test"
)

// Operation is one step of a [Patch].
type Operation struct {
	Op   Op
	Path jsontext.Pointer
	// From is the source of a Move or Copy. Other operations ignore it.
	From jsontext.Pointer
	// Value is the JSON value of an Add, Replace or Test, where nil is an
	// error and JSON null is jsontext.Value("null"). Other operations
	// ignore it.
	Value jsontext.Value
}

// Patch is a JSON Patch (RFC 6902): operations applied in order. Decode one
// that comes from outside with [ParsePatch]. Patch also encodes and decodes
// itself with encoding/json, under the default limits.
type Patch []Operation

func (op Op) hasValue() bool { return op == Add || op == Replace || op == Test }

func (op Op) hasFrom() bool { return op == Move || op == Copy }

// check reports what makes the operation invalid whatever the document.
func (o *Operation) check() error {
	switch o.Op {
	case Add, Remove, Replace, Move, Copy, Test:
	default:
		return fmt.Errorf("%w: unknown op %q", ErrPatch, clip(string(o.Op), 32))
	}
	switch {
	case !o.Path.IsValid():
		return fmt.Errorf("%w: path is not a JSON Pointer", ErrPatch)
	case o.Op.hasFrom() && !o.From.IsValid():
		return fmt.Errorf("%w: from is not a JSON Pointer", ErrPatch)
	case o.Op.hasValue() && o.Value == nil:
		return fmt.Errorf("%w: %s without a value", ErrPatch, o.Op)
	case o.Op == Remove && o.Path == "":
		return fmt.Errorf("%w: the whole document cannot be removed", ErrPatch)
	case o.Op == Move && o.From != o.Path && o.From.Contains(o.Path):
		return fmt.Errorf("%w: a value cannot move into itself", ErrPatch)
	}
	return nil
}

// ParsePatch decodes a JSON Patch strictly. It fails with [ErrPatch] if data
// is not valid JSON, repeats an object member, or holds an operation that is
// unknown, lacks a member it needs, has a malformed pointer, removes the whole
// document or moves a value into itself. As RFC 6902 requires, members that an
// operation does not define are ignored.
//
// For an operation that is invalid, the [Error] has its index in Op.
func ParsePatch(data []byte, opts ...Option) (Patch, error) {
	lim := limitsOf(opts)
	outer := lim
	outer.depth += 2 // values are inside the array of operations and an operation
	root, err := parse(data, outer, ErrPatch)
	if err != nil {
		return nil, err
	}
	if root.kind != array {
		return nil, fail("", fmt.Errorf("%w: not an array of operations", ErrPatch))
	}
	if n := len(root.box.items); n > lim.ops {
		return nil, fail("", lim.tooMany(n))
	}
	patch := make(Patch, len(root.box.items))
	for i, n := range root.box.items {
		if patch[i], err = operation(n); err != nil {
			return nil, &Error{Op: i, Path: patch[i].Path, Err: err}
		}
	}
	return patch, nil
}

func (l limits) tooMany(n int) error {
	return fmt.Errorf("%w: %d operations, more than %d", ErrLimit, n, l.ops)
}

func operation(n *node) (Operation, error) {
	var o Operation
	if n.kind != object {
		return o, fmt.Errorf("%w: operation is not an object", ErrPatch)
	}
	text := func(name string) (string, error) {
		m := n.member(name)
		if m == nil {
			return "", fmt.Errorf("%w: operation without %q", ErrPatch, name)
		}
		if m.val.kind != str {
			return "", fmt.Errorf("%w: %q is not a string", ErrPatch, name)
		}
		return unquote(m.val.text), nil
	}
	op, err := text("op")
	if err != nil {
		return o, err
	}
	o.Op = Op(op)
	path, err := text("path")
	if err != nil {
		return o, err
	}
	o.Path = jsontext.Pointer(path)
	if o.Op.hasFrom() {
		from, err := text("from")
		if err != nil {
			return o, err
		}
		o.From = jsontext.Pointer(from)
	}
	if m := n.member("value"); m != nil && o.Op.hasValue() {
		o.Value = m.val.encode()
	}
	return o, o.check()
}

// UnmarshalJSON decodes a patch with [ParsePatch] and the default limits.
func (p *Patch) UnmarshalJSON(data []byte) error {
	patch, err := ParsePatch(data)
	if err == nil {
		*p = patch
	}
	return err
}

// MarshalJSON encodes the patch as RFC 6902 defines it. It fails with
// [ErrPatch] if an operation is invalid. A nil patch is an empty array.
func (p Patch) MarshalJSON() ([]byte, error) {
	b := []byte{'['}
	for i := range p {
		if i > 0 {
			b = append(b, ',')
		}
		o := &p[i]
		err := o.check()
		if err == nil && o.Op.hasValue() && !o.Value.IsValid() {
			err = fmt.Errorf("%w: value is not valid JSON", ErrPatch)
		}
		if err != nil {
			return nil, &Error{Op: i, Path: o.Path, Err: err}
		}
		b = o.append(b)
	}
	return append(b, ']'), nil
}

func (o *Operation) append(b []byte) []byte {
	b = append(b, `{"op":"`...)
	b = append(b, o.Op...)
	if o.Op.hasFrom() {
		b = append(b, `","from":`...)
		b, _ = jsontext.AppendQuote(b, o.From)
		b = append(b, `,"path":`...)
	} else {
		b = append(b, `","path":`...)
	}
	b, _ = jsontext.AppendQuote(b, o.Path)
	if o.Op.hasValue() {
		b = append(b, `,"value":`...)
		b = append(b, o.Value...)
	}
	return append(b, '}')
}

// Apply applies the operations in order to doc and returns the patched
// document. If any operation fails, Apply returns an [Error] with its index
// and no document. doc is never modified.
//
// The result is compact. It keeps the order of members and the digits of
// numbers. A test compares objects regardless of the order of members, and
// numbers by exact value, so 1 equals 1.0 and 9007199254740993 does not equal
// 9007199254740992.
func (p Patch) Apply(doc []byte, opts ...Option) ([]byte, error) {
	lim := limitsOf(opts)
	if len(p) > lim.ops {
		return nil, fail("", lim.tooMany(len(p)))
	}
	root, err := parse(doc, lim, ErrDocument)
	if err != nil {
		return nil, err
	}
	e := editor{root: root, lim: lim}
	for i := range p {
		if path, err := e.apply(&p[i]); err != nil {
			return nil, &Error{Op: i, Path: path, Err: err}
		}
		if e.root.size()/2 > lim.bytes {
			return nil, &Error{Op: i, Path: p[i].Path, Err: lim.tooLarge("document grows")}
		}
	}
	if e.root.size() > lim.bytes {
		return nil, fail("", lim.tooLarge("result"))
	}
	return e.root.encode(), nil
}

// editor applies operations to a tree. A copied value is shared by both
// places until one of them changes, so a patch cannot use more memory than
// its size and that of the document warrant, whatever it copies.
type editor struct {
	root  *node
	lim   limits
	spine []*node // the containers from the root to the one being changed
}

// apply performs one operation. If it fails, it returns the path concerned.
func (e *editor) apply(o *Operation) (jsontext.Pointer, error) {
	if err := o.check(); err != nil {
		return o.Path, err
	}
	var val *node
	switch {
	case o.Op.hasValue():
		var err error
		if val, err = parse(o.Value, e.lim, ErrPatch); err != nil {
			return o.Path, err.(*Error).Err
		}
	case o.Op.hasFrom():
		if val = e.root.lookup(o.From); val == nil {
			return o.From, ErrNotFound
		}
	}
	switch o.Op {
	case Test:
		if n := e.root.lookup(o.Path); n == nil {
			return o.Path, ErrNotFound
		} else if !equal(n, val) {
			return o.Path, ErrTest
		}
		return "", nil
	case Move:
		if o.From == o.Path {
			return "", nil
		}
		if err := e.edit(o.From, Remove, nil); err != nil {
			return o.From, err
		}
		if from := e.spine[len(e.spine)-1].box; from.lent && val.owner != from {
			val.shared = true // the value is also in what from was cloned from
		}
	case Copy:
		val.shared = true
	}
	op := o.Op
	if op.hasFrom() {
		op = Add
	}
	return o.Path, e.edit(o.Path, op, val)
}

// edit adds, replaces or removes the value at path.
func (e *editor) edit(path jsontext.Pointer, op Op, val *node) error {
	if path == "" {
		e.root = val // removing the root has been ruled out
		return nil
	}
	parent, err := e.descend(path.Parent())
	if err != nil {
		return err
	}
	added := 0
	if val != nil {
		if added = val.height(); len(e.spine)+added > e.lim.depth {
			return e.lim.tooDeep()
		}
		val.owner = parent.box
	}
	token, before, removed := path.LastToken(), parent.box.size, 0
	if parent.kind == array {
		if op != Add {
			if old := parent.child(token); old != nil {
				removed = old.height()
			}
		}
		if err := parent.splice(token, op, val); err != nil {
			return err
		}
	} else {
		old := parent.member(token)
		if old == nil && op != Add {
			return ErrNotFound
		}
		if old != nil {
			removed = old.val.height()
		}
		if op == Remove {
			parent.unset(token)
		} else {
			parent.set(token, quote(token), val)
		}
	}
	e.resize(parent.box.size-before, added, removed)
	return nil
}

// resize updates the sizes and heights of the containers in e.spine after the
// last of them gained a child of height added and lost one of height removed.
func (e *editor) resize(grown, added, removed int) {
	for i, v := range slices.Backward(e.spine) {
		b := v.box
		if i < len(e.spine)-1 {
			b.size += grown
		}
		old := b.height
		switch {
		case old == 0 || added < 0 || removed == old-1 && added < removed:
			b.height = 0 // unknown until asked for
			added = -1
		default:
			b.height = max(old, added+1)
			added = b.height
		}
		removed = old
	}
}

// descend finds the container at path and makes it and those above it safe
// to change. It leaves them in e.spine.
func (e *editor) descend(path jsontext.Pointer) (*node, error) {
	e.spine = e.spine[:0]
	n := e.own(&e.root, nil)
	for token := range path.Tokens() {
		if n == nil {
			return nil, ErrNotFound
		}
		slot := n.slot(token)
		if slot == nil {
			return nil, ErrNotFound
		}
		n = e.own(slot, n.box)
	}
	if n == nil {
		return nil, ErrNotFound
	}
	return n, nil
}

// own returns the container in slot, a place in parent, or nil if there is a
// scalar. If the container may be in another place too, it is first replaced
// by a clone. It may be if it was copied, or if parent is a clone that still
// has it from the original. The original of a clone is never changed again: it
// is reached only through a copied node or another original.
func (e *editor) own(slot **node, parent *box) *node {
	n := *slot
	if n.box == nil {
		return nil
	}
	if n.shared || parent != nil && parent.lent && n.owner != parent {
		n = n.clone(parent)
		*slot = n
	}
	e.spine = append(e.spine, n)
	return n
}

func (n *node) slot(token string) **node {
	if n.kind == object {
		if m := n.member(token); m != nil {
			return &m.val
		}
	} else if i, ok := arrayIndex(token); ok && i < len(n.box.items) {
		return &n.box.items[i]
	}
	return nil
}

// splice changes one element of an array and keeps the size right.
func (n *node) splice(token string, op Op, val *node) error {
	b := n.box
	i, ok := arrayIndex(token)
	if op == Add && token == "-" {
		i, ok = len(b.items), true
	}
	if !ok || i > len(b.items) || i == len(b.items) && op != Add {
		return ErrNotFound
	}
	switch op {
	case Add:
		b.size += val.size() + min(len(b.items), 1)
		b.items = slices.Insert(b.items, i, val)
	case Remove:
		b.size -= b.items[i].size() + min(len(b.items)-1, 1)
		b.items = slices.Delete(b.items, i, i+1)
	default:
		b.size += val.size() - b.items[i].size()
		b.items[i] = val
	}
	return nil
}
