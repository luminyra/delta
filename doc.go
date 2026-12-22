// Package delta describes the difference between two values and applies it:
// JSON Merge Patch and JSON Patch for JSON documents, and change summaries and
// allow-listed partial updates for Go structs.
//
// # Documents
//
// [ApplyMerge] and [CreateMerge] implement JSON Merge Patch (RFC 7396), the
// format that looks like the document it changes. [ParsePatch], [Patch.Apply]
// and [CreatePatch] implement JSON Patch (RFC 6902), a list of operations at
// JSON Pointers (RFC 6901). [Lookup] reads the value at a pointer. Applying is
// all or nothing: the result is a new document, and an error comes without one.
//
// Numbers are never converted: they keep the digits they are written with and
// are compared by exact value. An object that repeats a member is an error,
// since programs disagree about what it means.
//
// # Structs
//
// [Merge] applies a merge patch from a client to a struct. It tells a member
// that is absent from one that is null, and changes only the [Paths] the caller
// may change. [Summarize] lists the fields that differ between two values of a
// struct type as [Change] values, for an audit record or a review screen. A
// delta tag omits a field or withholds its values.
//
// # Limits
//
// Patches come from clients, so every function bounds the size and depth of
// its inputs and results and the number of operations; see [MaxBytes],
// [MaxDepth] and [MaxOps]. Copy operations share memory, so a small patch
// cannot expand into a large document.
//
// # Errors
//
// Every error is an [*Error] with the path, and for a JSON Patch the index of
// the operation, and wraps one of the sentinel errors such as [ErrPatch],
// [ErrNotFound] or [ErrNotAllowed].
//
// All functions and methods are safe for concurrent use as long as the values
// passed to them are not modified at the same time.
package delta
