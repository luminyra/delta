package delta

import "encoding/json/jsontext"

// ApplyMerge applies a JSON Merge Patch (RFC 7396) to doc and returns the
// patched document. Members of an object patch replace the members of doc,
// null removes a member, nested objects merge, and any other value, arrays
// included, replaces what was there.
//
// The result is compact. It keeps the order of members and the digits of
// numbers. doc and patch are not modified.
func ApplyMerge(doc, patch []byte, opts ...Option) ([]byte, error) {
	lim := limitsOf(opts)
	target, err := parse(doc, lim, ErrDocument)
	if err != nil {
		return nil, err
	}
	p, err := parse(patch, lim, ErrPatch)
	if err != nil {
		return nil, err
	}
	result := merge(target, p)
	if result.size() > lim.bytes {
		return nil, fail("", lim.tooLarge("result"))
	}
	return result.encode(), nil
}

// merge is the function MergePatch of RFC 7396. It changes target, which may
// be nil.
func merge(target, patch *node) *node {
	if patch.kind != object {
		return patch
	}
	if target == nil || target.kind != object {
		target = newObject()
	}
	for m := range patch.members() {
		if m.val.kind == null {
			target.unset(m.name)
			continue
		}
		var old *node
		if o := target.member(m.name); o != nil {
			old = o.val
		}
		merged := merge(old, m.val)
		if old != merged {
			target.set(m.name, m.quoted, merged)
		}
	}
	target.measure()
	return target
}

// CreateMerge returns the JSON Merge Patch that turns from into to, so that
// ApplyMerge(from, patch) equals to.
//
// A merge patch says "remove" with null, so it cannot set an object member to
// null. When to requires that, CreateMerge fails with [ErrNull] and the path
// of the first such member instead of returning a patch that does something
// else; use [CreatePatch] then. Nulls that from already has at the same place,
// and nulls inside arrays, are no obstacle.
//
// Numbers of equal value, such as 1 and 1.0, count as equal.
func CreateMerge(from, to []byte, opts ...Option) ([]byte, error) {
	lim := limitsOf(opts)
	a, b, err := parseBoth(from, to, lim)
	if err != nil {
		return nil, err
	}
	patch, err := newDiffer(lim).merge(a, b, nil)
	if err != nil {
		return nil, err
	}
	if patch.size() > lim.bytes {
		return nil, fail("", lim.tooLarge("result"))
	}
	return patch.encode(), nil
}

func parseBoth(from, to []byte, lim limits) (a, b *node, err error) {
	if a, err = parse(from, lim, ErrDocument); err != nil {
		return nil, nil, err
	}
	b, err = parse(to, lim, ErrDocument)
	return a, b, err
}

func (d *differ) merge(a, b *node, at *trail) (*node, error) {
	if a.kind != object || b.kind != object {
		return b, expressible(b, at)
	}
	patch := newObject()
	for m := range a.members() {
		o := b.member(m.name)
		switch {
		case o == nil:
			patch.box.members = append(patch.box.members, member{name: m.name, quoted: m.quoted, val: nullNode()})
		case !d.same(m.val, o.val):
			path := at.to(m.name)
			if o.val.kind == null {
				return nil, fail(path.pointer(), ErrNull)
			}
			val, err := d.merge(m.val, o.val, path)
			if err != nil {
				return nil, err
			}
			patch.box.members = append(patch.box.members, member{name: m.name, quoted: m.quoted, val: val})
		}
	}
	for m := range b.members() {
		if a.member(m.name) != nil {
			continue
		}
		path := at.to(m.name)
		if m.val.kind == null {
			return nil, fail(path.pointer(), ErrNull)
		}
		if err := expressible(m.val, path); err != nil {
			return nil, err
		}
		patch.box.members = append(patch.box.members, *m)
	}
	patch.measure()
	return patch, nil
}

// expressible fails if n, set as a whole by a merge patch, would lose
// members that are null.
func expressible(n *node, at *trail) error {
	for m := range n.members() {
		path := at.to(m.name)
		if m.val.kind == null {
			return fail(path.pointer(), ErrNull)
		}
		if err := expressible(m.val, path); err != nil {
			return err
		}
	}
	return nil
}

// Paths lists the locations a caller may change. A path stands for the value
// there and everything below it; "" stands for the whole document. An empty
// list allows nothing.
type Paths []jsontext.Pointer

// Cover reports whether path is on the list or lies below a path that is.
// The comparison is exact: it is case-sensitive and does not resolve array
// indexes or "-".
func (p Paths) Cover(path jsontext.Pointer) bool {
	for _, allowed := range p {
		if allowed.Contains(path) {
			return true
		}
	}
	return false
}
