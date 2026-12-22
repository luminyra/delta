package delta

import (
	"encoding/json/jsontext"
	"fmt"
	"hash/maphash"
	"iter"
	"slices"
	"strconv"
)

// CreatePatch returns a JSON Patch that turns from into to, so that applying
// it to from gives a document equal to to. It is empty when the two are equal;
// numbers of equal value, such as 1 and 1.0, count as equal. The patch has add,
// remove and replace operations only, and paths as deep as the changes are.
//
// Arrays are compared by finding their longest common subsequence, so an
// insertion at the front costs one operation; elements that changed in place
// are compared in turn. When two arrays differ by more than 1024 insertions
// and removals, they are compared position by position instead, which is
// still correct but may take many operations. When the patch would exceed
// MaxOps operations or MaxBytes bytes, it is a single replacement of the whole
// document. If even that exceeds MaxBytes, CreatePatch fails with [ErrLimit].
func CreatePatch(from, to []byte, opts ...Option) (Patch, error) {
	lim := limitsOf(opts)
	a, b, err := parseBoth(from, to, lim)
	if err != nil {
		return nil, err
	}
	w := patchWriter{differ: newDiffer(lim), size: 2}
	w.diff(a, b, nil)
	if w.full {
		w = patchWriter{differ: w.differ, size: 2}
		if w.emit(Replace, nil, b); w.full {
			return nil, fail("", lim.tooLarge("patch"))
		}
	}
	return w.patch, nil
}

type patchWriter struct {
	*differ
	patch Patch
	size  int
	full  bool // the patch would exceed a limit
}

func (w *patchWriter) emit(op Op, at *trail, val *node) {
	if w.full {
		return
	}
	o := Operation{Op: op, Path: at.pointer()}
	size := len(o.Path)
	if val != nil {
		size += val.size()
	}
	if len(w.patch) == w.lim.ops || w.size+size > w.lim.bytes {
		w.full = true
		return
	}
	if val != nil {
		o.Value = val.encode()
	}
	w.size += len(o.append(nil)) + 1
	w.full = w.size > w.lim.bytes
	w.patch = append(w.patch, o)
}

func (w *patchWriter) diff(a, b *node, at *trail) {
	switch {
	case w.full || w.same(a, b):
	case a.kind == object && b.kind == object:
		for m := range a.members() {
			if o := b.member(m.name); o != nil {
				w.diff(m.val, o.val, at.to(m.name))
			} else {
				w.emit(Remove, at.to(m.name), nil)
			}
		}
		for m := range b.members() {
			if a.member(m.name) == nil {
				w.emit(Add, at.to(m.name), m.val)
			}
		}
	case a.kind == array && b.kind == array:
		for g := range w.gaps(a.box.items, b.box.items) {
			for ; g.i < g.iEnd && g.j < g.jEnd; g.i, g.j = g.i+1, g.j+1 {
				w.diff(a.box.items[g.i], b.box.items[g.j], at.to(strconv.Itoa(g.j)))
			}
			// The elements before position j are those of b by now.
			for ; g.i < g.iEnd && !w.full; g.i++ {
				w.emit(Remove, at.to(strconv.Itoa(g.j)), nil)
			}
			for ; g.j < g.jEnd && !w.full; g.j++ {
				w.emit(Add, at.to(strconv.Itoa(g.j)), b.box.items[g.j])
			}
		}
	default:
		w.emit(Replace, at, b)
	}
}

// differ compares trees by hash. Its hashes are seeded at random, and equal
// hashes are confirmed before two values are taken as equal.
type differ struct {
	lim   limits
	seed  maphash.Seed
	steps int // left for aligning arrays
}

const (
	maxEdits = 1024    // insertions and removals found by aligning one array
	maxSteps = 1 << 24 // comparisons made to align the arrays of one call
)

func newDiffer(lim limits) *differ {
	return &differ{lim: lim, seed: maphash.MakeSeed(), steps: maxSteps}
}

func (d *differ) same(a, b *node) bool {
	// A Go value and one of another type may have the same JSON.
	mixed := (a.orig == nil) != (b.orig == nil)
	return (mixed || d.hash(a) == d.hash(b)) && equal(a, b)
}

// hash returns equal hashes for equal nodes.
func (d *differ) hash(n *node) uint64 {
	if n.orig != nil {
		if n.orig.key != "" {
			return maphash.String(d.seed, n.orig.key)
		}
		return 1 // only the type knows which values are equal
	}
	if n.box == nil {
		if n.kind == number {
			return maphash.Comparable(d.seed, decimalOf(n.text))
		}
		return maphash.String(d.seed, n.text)
	}
	if n.box.hash != 0 {
		return n.box.hash
	}
	type pair [2]uint64
	var h uint64
	if n.kind == object {
		h = 2
		for m := range n.members() {
			h += maphash.Comparable(d.seed, pair{maphash.String(d.seed, m.name), d.hash(m.val)})
		}
	} else {
		h = 3
		for _, c := range n.box.items {
			h = maphash.Comparable(d.seed, pair{h, d.hash(c)})
		}
	}
	n.box.hash = max(h, 1)
	return n.box.hash
}

// gap is a run of elements a[i:iEnd] that became b[j:jEnd].
type gap struct{ i, iEnd, j, jEnd int }

// gaps aligns two arrays and yields what lies between the elements they have
// in common, from the front to the back.
func (d *differ) gaps(a, b []*node) iter.Seq[gap] {
	return func(yield func(gap) bool) {
		ha, hb := make([]uint64, len(a)), make([]uint64, len(b))
		for i, n := range a {
			ha[i] = d.hash(n)
		}
		for j, n := range b {
			hb[j] = d.hash(n)
		}
		same := func(i, j int) bool {
			return ha[i] == hb[j] && (!a[i].weak || !b[j].weak || equal(a[i], b[j]))
		}
		lo := 0
		for lo < len(a) && lo < len(b) && same(lo, lo) {
			lo++
		}
		i, j := len(a), len(b)
		for i > lo && j > lo && same(i-1, j-1) {
			i, j = i-1, j-1
		}
		at := gap{i: lo, j: lo}
		for _, run := range d.align(i-lo, j-lo, func(x, y int) bool { return same(lo+x, lo+y) }) {
			at.iEnd, at.jEnd = lo+run.i, lo+run.j
			if (at.i < at.iEnd || at.j < at.jEnd) && !yield(at) {
				return
			}
			at.i, at.j = at.iEnd+run.n, at.jEnd+run.n
		}
		at.iEnd, at.jEnd = i, j
		if at.i < i || at.j < j {
			yield(at)
		}
	}
}

// run is a run of n common elements at i in one array and j in the other.
type run struct{ i, j, n int }

// align finds a longest common subsequence of two sequences of n and m
// elements with the greedy algorithm of Myers. It gives up and returns nil if
// they differ by more than maxEdits insertions and removals or no steps are
// left.
func (d *differ) align(n, m int, same func(i, j int) bool) []run {
	if n == 0 || m == 0 {
		return nil
	}
	// v[k+off] is the furthest i reached on diagonal k = i-j; trace[e]
	// holds the diagonals -e-1..e+1 of v before round e.
	limit := min(n+m, maxEdits)
	off := limit + 1
	v := make([]int32, 2*limit+3)
	var trace [][]int32
	for e := 0; e <= limit; e++ {
		trace = append(trace, slices.Clone(v[off-e-1:off+e+2]))
		for k := -e; k <= e; k += 2 {
			i := 0
			if e > 0 {
				i = from(v, off, e, k)
			}
			j := i - k
			for i < n && j < m && same(i, j) {
				i, j = i+1, j+1
				d.steps--
			}
			if d.steps--; d.steps < 0 {
				return nil
			}
			v[off+k] = int32(i)
			if i >= n && j >= m {
				return backtrack(trace, n, m)
			}
		}
	}
	return nil
}

// from returns where round e enters diagonal k: from the diagonal above by
// an insertion, or from the one below by a removal.
func from(v []int32, off, e, k int) int {
	if k == -e || k != e && v[off+k-1] < v[off+k+1] {
		return int(v[off+k+1])
	}
	return int(v[off+k-1]) + 1
}

func backtrack(trace [][]int32, n, m int) []run {
	var runs []run
	i, j := n, m
	for e, t := range slices.Backward(trace) {
		v, off, k := t, e+1, i-j
		start := 0
		if e > 0 {
			start = from(v, off, e, k)
		}
		if i > start {
			runs = append(runs, run{start, start - k, i - start})
		}
		if e == 0 {
			break
		}
		if k == -e || k != e && v[off+k-1] < v[off+k+1] {
			i, j = start, start-k-1
		} else {
			i, j = start-1, start-k
		}
	}
	slices.Reverse(runs)
	return runs
}

// path renders a trail and fails once the paths of one result take more bytes
// than a document may.
func (d *differ) path(at *trail, used *int) (jsontext.Pointer, error) {
	p := at.pointer()
	if *used += len(p); *used > d.lim.bytes {
		return "", fail("", fmt.Errorf("%w: paths take more than %d bytes", ErrLimit, d.lim.bytes))
	}
	return p, nil
}
