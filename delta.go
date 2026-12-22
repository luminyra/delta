package delta

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The kinds of failure. Every error this package returns is an [*Error] that
// wraps one of them; test for them with errors.Is.
var (
	// ErrPatch means the patch is malformed: it is not valid JSON, repeats
	// an object member, or breaks the rules of its format.
	ErrPatch = errors.New("invalid patch")
	// ErrDocument means a document given to be patched, compared or searched
	// is not valid JSON or repeats an object member.
	ErrDocument = errors.New("invalid document")
	// ErrLimit means an input or a result exceeds MaxBytes, MaxDepth or
	// MaxOps.
	ErrLimit = errors.New("limit exceeded")
	// ErrNotFound means a location does not exist in the document, or a
	// merge patch names a member the Go struct does not have.
	ErrNotFound = errors.New("no such location")
	// ErrTest means a test operation found a different value.
	ErrTest = errors.New("test failed")
	// ErrNull means a merge patch cannot express the change, because it
	// would have to set an object member to null.
	ErrNull = errors.New("a merge patch cannot set a member to null")
	// ErrNotAllowed means a merge patch changes a path that is not on the
	// allow-list.
	ErrNotAllowed = errors.New("change not allowed")
	// ErrType means a value does not fit the Go type it is meant for, or a
	// Go type cannot be compared or patched as JSON.
	ErrType = errors.New("unsuitable type")
)

// Error says what failed and where. Its message holds paths and Go types but
// never the values that were compared or patched. When a Go type refused a
// value, errors.As finds the error of its decoder, which may quote the value.
type Error struct {
	// Op is the index of the failing operation of a [Patch], or -1.
	Op int
	// Path is the location concerned, "" for the whole value. For
	// malformed input it is the location in that input.
	Path jsontext.Pointer
	// Err wraps one of the sentinel errors of this package.
	Err error
}

// Error describes the failure. Long paths and causes are cut, and paths are
// quoted, so the message is safe to log.
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("delta: ")
	if e.Op >= 0 {
		fmt.Fprintf(&b, "operation %d: ", e.Op)
	}
	if e.Path != "" {
		b.WriteString(strconv.Quote(clip(string(e.Path), 128)))
		b.WriteString(": ")
	}
	b.WriteString(clip(e.Err.Error(), 256))
	return b.String()
}

// Unwrap returns e.Err.
func (e *Error) Unwrap() error { return e.Err }

// refusal is an ErrType whose message leaves out the cause, since the message
// of a cause may quote a value.
type refusal struct {
	what  string
	cause error
}

func (r *refusal) Error() string   { return ErrType.Error() + ": " + r.what }
func (r *refusal) Unwrap() []error { return []error{ErrType, r.cause} }

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func fail(path jsontext.Pointer, err error) error { return &Error{Op: -1, Path: path, Err: err} }

// The limits that apply without options.
const (
	DefaultMaxBytes = 1 << 20
	DefaultMaxDepth = 100
	DefaultMaxOps   = 1000
)

// maxDepth caps MaxDepth, which bounds the recursion of every function.
const maxDepth = 1000

type limits struct{ bytes, depth, ops int }

// Option changes a limit. The limits exist because patches often come from
// clients that are not trusted; raise one only as far as needed.
type Option func(*limits)

// MaxBytes limits the size of each document and patch, and of each result, to
// n bytes; for a Go value the size of its JSON counts. While a [Patch] is applied, the document may grow to twice that,
// however many copy operations the patch has. A value below 1 means
// DefaultMaxBytes.
func MaxBytes(n int) Option { return func(l *limits) { l.bytes = n } }

// MaxDepth limits how deeply arrays and objects nest to n levels. A value
// below 1 means DefaultMaxDepth; values above 1000 mean 1000.
func MaxDepth(n int) Option { return func(l *limits) { l.depth = min(n, maxDepth) } }

// MaxOps limits a [Patch] to n operations. A value below 1 means
// DefaultMaxOps.
func MaxOps(n int) Option { return func(l *limits) { l.ops = n } }

func limitsOf(opts []Option) limits {
	var l limits
	for _, opt := range opts {
		opt(&l)
	}
	for _, f := range []struct {
		n   *int
		def int
	}{{&l.bytes, DefaultMaxBytes}, {&l.depth, DefaultMaxDepth}, {&l.ops, DefaultMaxOps}} {
		if *f.n < 1 {
			*f.n = f.def
		}
	}
	return l
}

func (l limits) tooLarge(what string) error {
	return fmt.Errorf("%w: %s larger than %d bytes", ErrLimit, what, l.bytes)
}

func (l limits) tooDeep() error {
	return fmt.Errorf("%w: nested deeper than %d levels", ErrLimit, l.depth)
}

// trail is a path built while descending and rendered only when needed, so
// that long names cost nothing on the way down.
type trail struct {
	up    *trail
	token string
}

func (t *trail) to(token string) *trail { return &trail{t, token} }

func (t *trail) pointer() jsontext.Pointer {
	var tokens []string
	size := 0
	for ; t != nil; t = t.up {
		tokens = append(tokens, t.token)
		size += 1 + len(t.token)
	}
	b := make([]byte, 0, size)
	for _, token := range slices.Backward(tokens) {
		b = appendToken(b, token)
	}
	return jsontext.Pointer(b)
}

func appendToken(b []byte, token string) []byte {
	b = append(b, '/')
	for _, r := range token {
		switch r {
		case '~':
			b = append(b, "~0"...)
		case '/':
			b = append(b, "~1"...)
		default:
			b = utf8.AppendRune(b, r)
		}
	}
	return b
}

// Lookup returns the value that a JSON Pointer (RFC 6901) refers to in doc.
// The empty pointer refers to the whole document. It fails with [ErrNotFound]
// when there is no such value; "-", which names the position after the last
// element of an array, never refers to one.
func Lookup(doc []byte, path jsontext.Pointer, opts ...Option) (jsontext.Value, error) {
	if !path.IsValid() {
		return nil, fail(path, fmt.Errorf("%w: invalid JSON Pointer", ErrNotFound))
	}
	root, err := parse(doc, limitsOf(opts), ErrDocument)
	if err != nil {
		return nil, err
	}
	n := root.lookup(path)
	if n == nil {
		return nil, fail(path, ErrNotFound)
	}
	return n.encode(), nil
}
