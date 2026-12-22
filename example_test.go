package delta_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/luminyra/delta"
)

type Address struct {
	City string `json:"city"`
	Zip  string `json:"zip"`
}

type Profile struct {
	Name     string    `json:"name"`
	Nickname *string   `json:"nickname"`
	Address  *Address  `json:"address"`
	Tags     []string  `json:"tags"`
	Role     string    `json:"role"`
	Token    string    `json:"token" delta:"sensitive"`
	Updated  time.Time `json:"updated" delta:"-"`
}

func Example() {
	nickname := "Annie"
	profile := Profile{
		Name: "Ann", Nickname: &nickname, Address: &Address{City: "Oslo", Zip: "0150"},
		Tags: []string{"staff"}, Role: "member",
	}

	// The body of a PATCH request. The client may change these paths only.
	body := []byte(`{"nickname": null, "address": {"city": "Bergen"}}`)
	allowed := delta.Paths{"/name", "/nickname", "/address"}

	updated := profile
	if err := delta.Merge(&updated, body, allowed); err != nil {
		fmt.Println(err)
		return
	}
	changes, err := delta.Summarize(profile, updated)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, c := range changes {
		fmt.Printf("%s: %s -> %s\n", c.Path, c.Before, c.After)
	}

	err = delta.Merge(&updated, []byte(`{"name": "Eve", "role": "admin"}`), allowed)
	fmt.Println(err)
	fmt.Println(updated.Name, errors.Is(err, delta.ErrNotAllowed))
	// Output:
	// /nickname: "Annie" -> null
	// /address/city: "Oslo" -> "Bergen"
	// delta: "/role": change not allowed
	// Ann true
}

func ExampleApplyMerge() {
	doc := []byte(`{"title": "Hello", "author": {"name": "Ann", "email": "ann@example.com"}, "views": 9007199254740993}`)
	patch := []byte(`{"title": "Hello!", "author": {"email": null}}`)
	out, err := delta.ApplyMerge(doc, patch)
	fmt.Println(string(out), err)
	// Output:
	// {"title":"Hello!","author":{"name":"Ann"},"views":9007199254740993} <nil>
}

func ExampleCreateMerge() {
	from := []byte(`{"name": "Ann", "age": 30, "city": "Oslo"}`)
	patch, err := delta.CreateMerge(from, []byte(`{"name": "Ann", "age": 31}`))
	fmt.Println(string(patch), err)

	// "Set city to null" and "remove city" look the same in a merge patch.
	to := []byte(`{"name": "Ann", "age": 30, "city": null}`)
	_, err = delta.CreateMerge(from, to)
	fmt.Println(err)
	if errors.Is(err, delta.ErrNull) {
		p, _ := delta.CreatePatch(from, to)
		out, _ := json.Marshal(p)
		fmt.Println(string(out))
	}
	// Output:
	// {"age":31,"city":null} <nil>
	// delta: "/city": a merge patch cannot set a member to null
	// [{"op":"replace","path":"/city","value":null}]
}

func ExampleParsePatch() {
	patch, err := delta.ParsePatch([]byte(`[
		{"op": "test", "path": "/version", "value": 7},
		{"op": "replace", "path": "/version", "value": 8},
		{"op": "add", "path": "/tags/-", "value": "new"}
	]`))
	if err != nil {
		fmt.Println(err)
		return
	}
	out, err := patch.Apply([]byte(`{"version": 7, "tags": ["old"]}`))
	fmt.Println(string(out), err)

	_, err = patch.Apply([]byte(`{"version": 8, "tags": ["old"]}`))
	fmt.Println(err)

	_, err = delta.ParsePatch([]byte(`[{"op": "remove", "path": "tags"}]`))
	fmt.Println(err)
	// Output:
	// {"version":8,"tags":["old","new"]} <nil>
	// delta: operation 0: "/version": test failed
	// delta: operation 0: "tags": invalid patch: path is not a JSON Pointer
}

func ExampleCreatePatch() {
	patch, err := delta.CreatePatch(
		[]byte(`{"steps": ["build", "deploy"], "owner": {"name": "Ann"}}`),
		[]byte(`{"steps": ["lint", "build", "deploy"], "owner": {"name": "Bob"}}`),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, op := range patch {
		fmt.Println(op.Op, op.Path, op.Value)
	}
	// Output:
	// add /steps/0 "lint"
	// replace /owner/name "Bob"
}

// Check a JSON Patch against an allow-list before applying it. From counts too,
// since a move changes it and a copy reveals it, and so do the paths of test
// operations, which reveal values.
func ExamplePaths_Cover() {
	allowed := delta.Paths{"/title", "/tags"}
	patch, err := delta.ParsePatch([]byte(`[
		{"op": "add", "path": "/tags/-", "value": "new"},
		{"op": "copy", "from": "/secret", "path": "/title"}
	]`))
	if err != nil {
		fmt.Println(err)
		return
	}
	for i, op := range patch {
		if !allowed.Cover(op.Path) || (op.Op == delta.Move || op.Op == delta.Copy) && !allowed.Cover(op.From) {
			fmt.Printf("operation %d is not allowed\n", i)
		}
	}
	// Output:
	// operation 1 is not allowed
}

func ExampleSummarize() {
	before := Profile{Name: "Ann", Tags: []string{"staff", "beta"}, Token: "s3cret"}
	after := Profile{Name: "Ann", Tags: []string{"beta", "admin"}, Token: "chang3d", Updated: time.Now()}
	changes, err := delta.Summarize(before, after)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, c := range changes {
		out, _ := json.Marshal(c)
		fmt.Println(string(out))
	}
	// Output:
	// {"path":"/tags/0","before":"staff"}
	// {"path":"/tags/1","after":"admin"}
	// {"path":"/token","sensitive":true}
}

func ExampleMerge() {
	profile := Profile{Name: "Ann", Role: "member"}
	allowed := delta.Paths{"/name", "/address/city"}
	for _, body := range []string{
		`{"address": {"city": "Oslo"}}`, // creates the address
		`{"address": null}`,
		`{"name": 5}`,
	} {
		if err := delta.Merge(&profile, []byte(body), allowed); err != nil {
			fmt.Println(err)
		}
	}
	fmt.Println(profile.Name, profile.Address.City)
	// Output:
	// delta: "/address": change not allowed
	// delta: "/name": unsuitable type: cannot decode the value as string
	// Ann Oslo
}

func ExampleLookup() {
	doc := []byte(`{"a/b": [10, {"m~n": 12345678901234567890}]}`)
	v, err := delta.Lookup(doc, "/a~1b/1/m~0n")
	fmt.Println(v, err)
	_, err = delta.Lookup(doc, "/a~1b/2")
	fmt.Println(err)
	// Output:
	// 12345678901234567890 <nil>
	// delta: "/a~1b/2": no such location
}
