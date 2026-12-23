# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-12-23

Released as `v0.1.0`.

### Added

- `ApplyMerge` and `CreateMerge` apply and create JSON Merge Patches (RFC 7396). `CreateMerge` fails with `ErrNull` and the path when the change needs a member set to null, which the format cannot express.
- `ParsePatch`, `Patch.Apply` and `CreatePatch` decode, apply and create JSON Patches (RFC 6902). Decoding is strict, applying is all or nothing, and created patches align arrays by their longest common subsequence.
- `Lookup` reads the value at a JSON Pointer (RFC 6901).
- `Merge` applies a merge patch to a Go struct. It tells absent from null, changes only the `Paths` it is given, and leaves the struct unchanged on failure.
- `Summarize` lists the differences between two values of a struct type as `Change` values with JSON field names. The tags `delta:"-"` and `delta:"sensitive"` omit a field and withhold its values.
- `MaxBytes`, `MaxDepth` and `MaxOps` change the limits that every function applies to its inputs and results.
- Numbers keep their digits and are compared by exact value. Objects that repeat a member are refused.
