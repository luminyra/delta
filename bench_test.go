package delta

import (
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"testing"
)

// benchDoc returns an object with n records, of which every step-th differs
// between versions.
func benchDoc(n, step, version int) []byte {
	var b strings.Builder
	b.WriteString(`{"records":[`)
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		v := 0
		if i%step == step/2 {
			v = version
		}
		fmt.Fprintf(&b, `{"id":%d,"name":"record %d","tags":["a","b"],"version":%d}`, i, i, v)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func BenchmarkCreatePatch(b *testing.B) {
	for _, n := range []int{10, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			from, to := benchDoc(n, 10, 1), benchDoc(n, 10, 2)
			b.SetBytes(int64(len(from) + len(to)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := CreatePatch(from, to); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkApply(b *testing.B) {
	for _, n := range []int{10, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			from := benchDoc(n, 10, 1)
			p, err := CreatePatch(from, benchDoc(n, 10, 2))
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(from)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.Apply(from); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCopy is a hostile patch: it copies most of a large document and
// changes the copy, again and again.
func BenchmarkCopy(b *testing.B) {
	doc := []byte(`{"a":[` + strings.Repeat("0,", 200_000) + `0]}`)
	var p Patch
	for range 500 {
		p = append(p, Operation{Op: Copy, From: "/a", Path: "/b"}, Operation{Op: Replace, Path: "/b/7", Value: jsontext.Value("1")})
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.Apply(doc); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkApplyMerge(b *testing.B) {
	doc, patch := benchDoc(1000, 10, 1), []byte(`{"name":"x","records":null}`)
	b.SetBytes(int64(len(doc)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ApplyMerge(doc, patch); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSummarize(b *testing.B) {
	before, after := newProfile(), newProfile()
	after.Name, after.Settings.Theme = "Bob", "light"
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Summarize(before, after); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMerge(b *testing.B) {
	p := newProfile()
	patch, allow := []byte(`{"name":"Bob","address":{"city":"Rome"}}`), Paths{"/name", "/address/city"}
	b.ReportAllocs()
	for b.Loop() {
		if err := Merge(&p, patch, allow); err != nil {
			b.Fatal(err)
		}
	}
}
