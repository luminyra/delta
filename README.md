<img align="right" src="https://images.luminyra.dev/luminyra/github/delta/logo-v5.webp" alt="A triangular patch stitched to teal cloth." width="96" height="96">

# delta

[![Go Reference](https://pkg.go.dev/badge/github.com/luminyra/delta.svg)](https://pkg.go.dev/github.com/luminyra/delta)
[![CI](https://github.com/luminyra/delta/actions/workflows/ci.yml/badge.svg)](https://github.com/luminyra/delta/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/luminyra/delta)](https://goreportcard.com/report/github.com/luminyra/delta)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/doc/devel/release)

delta works with the difference between two values. It applies the patch a client sends to a document or a Go struct, creates patches from two documents, and lists what changed between two structs for an audit record or a review screen. The name is the usual symbol for a difference, Δ.

- **Partial updates that stay in bounds.** `Merge` applies a JSON Merge Patch to a struct, tells a field set to null from one left out, and changes only the paths the caller may change. If anything is wrong, the struct is left as it was.
- **Change summaries.** `Summarize` compares two values of a struct type and returns path, before and after, named by JSON fields. Tags leave a field out or report its change without its values.
- **Both standard formats.** JSON Merge Patch (RFC 7396) and JSON Patch (RFC 6902) with JSON Pointer (RFC 6901), to apply and to create. `CreateMerge` reports the changes a merge patch cannot express instead of returning a wrong patch.
- **Exact and strict.** Numbers keep their digits and are compared by exact value, so 9007199254740993 stays itself. Objects that repeat a member are refused.
- **Made for untrusted input.** Size, depth and number of operations are bounded, and copy operations share memory, so a small patch cannot blow up a document.

<p align="center"><img src="https://images.luminyra.dev/luminyra/github/delta/cover.webp" alt="A needle and spool sit beside a triangular patch stitched onto teal fabric." width="640"></p>

## Contents

- [When to use it](#when-to-use-it) · [Install](#install) · [Getting started](#getting-started)
- [Common tasks](#common-tasks) · [How it works](#how-it-works) · [API at a glance](#api-at-a-glance) · [Development](#development)

## When to use it

Use delta for the `PATCH` endpoints of an API, for recording which fields an update changed, for showing a change before it is approved, and for sending small updates of JSON documents between programs.

Do not use it for:

- **Text or line diffs.** Strings are compared whole.
- **Merging concurrent edits.** There is no three-way merge and no CRDT. A `test` operation or a version check detects a conflict, but resolving it is up to the application.
- **Validation.** `Merge` checks paths and types, not whether a name is too long. Validate the updated struct before saving it.
- **Comparing values in tests.** [go-cmp](https://github.com/google/go-cmp) compares any Go value, unexported fields included, and prints a readable report. delta sees what `encoding/json` sees.

Two established libraries cover parts of this. [evanphx/json-patch](https://github.com/evanphx/json-patch) applies both formats, creates merge patches, is widely used, and decodes only the parts of a document a patch touches, which suits small patches to large documents. By default it accepts negative array indexes and repeated members and does not limit what copy operations add. [wI2L/jsondiff](https://github.com/wI2L/jsondiff) creates both formats and has more options for JSON Patch than delta, such as `move` and `copy` operations and invertible patches. It does not apply patches, and it compares numbers as `float64` unless given another decoder. Both answer a change that sets a member to null with a merge patch that removes it.

## Install

```sh
go get github.com/luminyra/delta@main
```

There is no tagged version yet, hence `@main`; the API may still change. Requires Go 1.27 or later. delta imports only the standard library.

## Getting started

```go
package main

import (
	"fmt"
	"log"

	"github.com/luminyra/delta"
)

type Address struct {
	City string `json:"city"`
	Zip  string `json:"zip"`
}

type Profile struct {
	Name     string   `json:"name"`
	Nickname *string  `json:"nickname"`
	Address  *Address `json:"address"`
	Role     string   `json:"role"`
	Token    string   `json:"token" delta:"sensitive"`
}

func main() {
	profile := Profile{
		Name: "Ann", Nickname: new("Annie"), Role: "member", Token: "s3cret",
		Address: &Address{City: "Oslo", Zip: "0150"},
	}

	// The body of a PATCH request, and what this caller may change.
	body := []byte(`{"nickname": null, "address": {"city": "Bergen"}}`)
	allowed := delta.Paths{"/name", "/nickname", "/address"}

	updated := profile
	if err := delta.Merge(&updated, body, allowed); err != nil {
		log.Fatal(err)
	}
	updated.Token = "n3w" // rotated by the server

	changes, err := delta.Summarize(profile, updated)
	if err != nil {
		log.Fatal(err)
	}
	for _, c := range changes {
		fmt.Printf("%s: %s -> %s (withheld: %t)\n", c.Path, c.Before, c.After, c.Sensitive)
	}

	err = delta.Merge(&updated, []byte(`{"name": "Eve", "role": "admin"}`), allowed)
	fmt.Println(err)
	fmt.Println(updated.Name)
}
```

```text
/nickname: "Annie" -> null (withheld: false)
/address/city: "Oslo" -> "Bergen" (withheld: false)
/token: null -> null (withheld: true)
delta: "/role": change not allowed
Ann
```

`updated := profile` is a shallow copy, and that is enough: `Merge` replaces the pointers, maps and slices it changes with copies, so `profile` still holds the old address.

<a href="https://images.luminyra.dev/luminyra/github/delta/demo.webp"><img src="https://images.luminyra.dev/luminyra/github/delta/demo.webp" alt="The first patch clears Annie and changes Oslo to Bergen. The next patch requests a forbidden role change, so the name stays Ann." width="960"></a>

## Common tasks

### Handle a PATCH request

Merge into a copy, validate it, and save it. The kind of error tells which status to answer with:

```go
updated := profile
err := delta.Merge(&updated, body, delta.Paths{"/name", "/address"})
switch {
case errors.Is(err, delta.ErrPatch):
	// 400: not JSON, a repeated member, or not an object
case errors.Is(err, delta.ErrLimit):
	// 413: larger or deeper than allowed
case errors.Is(err, delta.ErrNotAllowed):
	// 403: a path outside the list
case errors.Is(err, delta.ErrNotFound), errors.Is(err, delta.ErrType):
	// 422: an unknown field, or a value that does not fit it
}
if e, ok := errors.AsType[*delta.Error](err); ok {
	log.Print(e.Path) // where
}
```

Read the body with `http.MaxBytesReader` first; delta's limits apply to bytes already in memory. The message of an error names paths and Go types but never the values.

| Member of the patch | Effect on the field |
| --- | --- |
| absent | unchanged |
| `null` | set to its zero value; for a map, the entry is deleted |
| object, for a struct, pointer to one, map or JSON value | merged into it; what does not exist is created |
| anything else, arrays included | replaces the value |

Members match fields by their exact JSON name, and an unknown member is an error. A `time.Duration` is a string such as `"1m30s"`, never a number. In a field of type `any`, a number becomes a `float64` as usual, except an integer that `float64` cannot hold, which becomes a `json.Number`.

A field with `json:"-"` cannot be named by a patch and survives a merge into its struct. It is lost when the struct as a whole is replaced: by `null`, or as an element of an array, since an array is always replaced entirely. A type with its own JSON methods is merged through its JSON, so fields it does not encode are lost when an object is merged into it. Structs behind changed pointers are copied, which rules out structs that hold a mutex by value.

### Choose what a caller may change

A path on the list covers everything below it, and `""` covers the whole struct. An empty list allows nothing. All members are checked against the list before any value is decoded, whether or not they would change anything. A path that names no field of the struct is a mistake in the program and fails with `ErrType`, so a typo shows in the first test.

Allowing `/address/city` lets the caller create the address in order to set the city, but not remove or replace it: `{"address": null}` and `{"address": {}}` need `/address`.

For a JSON Patch, check each operation with `Paths.Cover` before applying it. Check `From` as well, since `copy` reveals a value, and `test` operations too, since they confirm a guess:

```go
for _, op := range patch {
	if !allowed.Cover(op.Path) || (op.Op == delta.Move || op.Op == delta.Copy) && !allowed.Cover(op.From) {
		return errForbidden
	}
}
```

### Record what changed

A `Change` encodes as a JSON object, so a list of them fits an audit record, a `jsonb` column or an API response:

```go
changes, err := delta.Summarize(before, after)
attrs := map[string]any{"changes": changes}
// {"changes":[{"path":"/address/city","before":"Oslo","after":"Bergen"},{"path":"/token","sensitive":true}]}
```

`before` is missing for a value that was added, and `after` for one that was removed; JSON `null` means a nil pointer. Tags say what to do with a field:

```go
type User struct {
	Email    string    `json:"email"`
	Updated  time.Time `json:"updated" delta:"-"`       // never reported
	Token    string    `json:"token" delta:"sensitive"` // reported, values withheld
	PassHash []byte    `json:"-" delta:"sensitive"`     // hidden from JSON, but reported as /PassHash
}
```

A value that contains a sensitive field, such as a whole element added to a list, is shown without that field and marked `sensitive`. An unknown `delta` tag is an error, so a misspelt one cannot expose a value. The tag does not affect `Merge` or the document functions: a merge patch can set a sensitive field if its path is allowed.

Unexported fields, and those with `json:"-"` and no `delta` tag, are not compared. A struct type with nothing but unexported fields needs an `Equal` method or a JSON encoding, or the field that holds it `delta:"-"`; otherwise `Summarize` fails rather than miss a change. A type whose JSON hides its value is still compared by value if it is a string, number, bool or byte slice; other such types need an `Equal` method.

Array elements are matched by content, not by an ID. When several neighbours change at once, an element may be reported as changed into another one.

### Patch JSON documents

```go
out, err := delta.ApplyMerge(doc, []byte(`{"title": "Hello!", "author": {"email": null}}`))

patch, err := delta.ParsePatch(body) // [{"op": "test", "path": "/version", "value": 7}, ...]
if err != nil {
	return err
}
out, err = patch.Apply(doc)
```

The result is compact JSON with the members in their order and the digits of numbers as they were. If an operation fails, there is no result, and `Error.Op` is its index. A failed `test` is `ErrTest`; a missing target is `ErrNotFound`.

Decoding is strict: an unknown `op`, a missing member, a malformed pointer, a repeated member, removing the whole document, or moving a value into itself fails with `ErrPatch` before anything is applied. Members RFC 6902 does not define are ignored, as it requires. `Patch` implements `json.Unmarshaler` with the same rules and the default limits, so it can be a field of a request.

### Create patches

```go
patch, err := delta.CreatePatch(from, to) // JSON Patch
merge, err := delta.CreateMerge(from, to) // JSON Merge Patch
if errors.Is(err, delta.ErrNull) {
	// to has a member set to null, which a merge patch would remove
}
```

Applying the patch to `from` gives a document equal to `to`. Numbers of equal value, such as `1` and `1.0`, count as equal and are not patched.

### Change the limits

| Option | Default | Bounds |
| --- | --- | --- |
| `delta.MaxBytes(n)` | 1 MiB | each input and each result |
| `delta.MaxDepth(n)` | 100 | nesting of arrays and objects; at most 1000 |
| `delta.MaxOps(n)` | 1000 | operations in a JSON Patch |

Every function takes them as last arguments. Beyond a limit, functions fail with `ErrLimit`. Memory stays proportional to the size of the inputs. So does time, except in `Patch.Apply`, where each operation on a very wide array or object can cost time proportional to its width: a hostile patch of 1000 operations against a document that is itself close to 1 MiB can take seconds. Lower `MaxOps` or `MaxBytes` where that matters, and keep their product in mind when raising both. Numbers with an exponent beyond ±10¹⁸ are refused.

## How it works

A document is decoded with `encoding/json/jsontext` into a tree in which numbers keep their text. Two numbers are compared by reducing each to digits and a power of ten, without `float64` or big integers.

`Patch.Apply` edits that tree. `copy` puts the same subtree in a second place and marks it as shared; an operation that later changes something inside copies only the containers on the way to it. Each container knows its size as JSON, so growth is noticed at the operation that causes it: the document may reach twice `MaxBytes` along the way, and must be within it at the end. The caller's bytes are never written to, so a failure needs no undoing.

`CreatePatch` hashes every subtree to skip those that are equal. For two arrays it sets aside the common front and back and finds a longest common subsequence of the rest with Myers' algorithm; elements left over at the same place are compared in turn, so a change inside an element becomes a patch inside it. When two arrays differ by more than 1024 insertions and removals, or one call has made 16 million comparisons, elements are compared position by position, which is correct but not short. When the patch would exceed `MaxOps` or `MaxBytes`, it is a single `replace` of the whole document. Patches use `add`, `remove` and `replace` only.

`Summarize` builds the same trees from the Go values, with the fields and names `encoding/json` would use, and compares them the same way. A type with an `Equal` method decides for itself; for `time.Time` that means the same instant.

`Merge` walks the patch and the struct together, decodes each new value separately, and collects the assignments. They are made only when the whole patch has been decoded, and none of them can fail.

## API at a glance

| Task | API |
| --- | --- |
| Merge patches | `ApplyMerge`, `CreateMerge` |
| JSON patches | `ParsePatch`, `CreatePatch`, `Patch`, `Patch.Apply`, `Operation`, `Op`, `Add`, `Remove`, `Replace`, `Move`, `Copy`, `Test` |
| Read a value | `Lookup` |
| Update a struct | `Merge`, `Paths`, `Paths.Cover` |
| List changes | `Summarize`, `Change` |
| Limits | `Option`, `MaxBytes`, `MaxDepth`, `MaxOps`, `DefaultMaxBytes`, `DefaultMaxDepth`, `DefaultMaxOps` |
| Errors | `Error`, `ErrPatch`, `ErrDocument`, `ErrLimit`, `ErrNotFound`, `ErrTest`, `ErrNull`, `ErrNotAllowed`, `ErrType` |

## Development

`make check` checks formatting and module metadata, vets, runs shuffled race tests, enforces 95% statement coverage, fuzzes and runs the examples. To fuzz for longer, run `make fuzz FUZZTIME=1m`.

The tests run the examples of the RFCs and the public [json-patch-tests](https://github.com/json-patch/json-patch-tests) suite, whose [vectors](testdata/json-patch-tests) are included under the Apache License 2.0. They also compare both formats with a slow, simple implementation on thousands of random documents, and check that applying a created patch gives the target. `FuzzApply` and `FuzzCreate` do the same with fuzzed input. `FuzzMerge` checks that a merge changes only allowed paths, and nothing at all when it fails.

Run `make bench` to measure. The module and its tests depend only on the Go standard library.

## Versioning

delta follows [semantic versioning](https://semver.org/). Minor releases before v1.0 may change the API. Changes are listed in the [changelog](CHANGELOG.md).

## Contributing

Questions, bug reports and pull requests are welcome. See the [contributing guide](https://github.com/luminyra/.github/blob/main/CONTRIBUTING.md) and [security policy](https://github.com/luminyra/.github/blob/main/SECURITY.md).

delta is released under the [MIT License](LICENSE). The test vectors in `testdata/json-patch-tests` are under the [Apache License 2.0](testdata/json-patch-tests/LICENSE).
