// Package contract holds the Lunafold protocol v1 wire types, constants and error codes for Go,
// and the seam interfaces between the A1 (sync), A2 (agent state, Claude adapter) and A3 (runtime)
// components (contracts/architecture.md §5).
//
// The source of truth is contracts/*.md and contracts/schema/*.json. Every struct mirrors the schema
// def of the same name (Go initialisms aside: Id → ID); json tags carry the exact wire names. The
// conformance test decodes every valid example in contracts/examples with DisallowUnknownFields,
// re-encodes it and compares the JSON, and checks field names, nullability and optionality against
// the schemas.
//
// Field conventions:
//
//   - required, not nullable: plain value, no omit option. Required arrays and maps must be non-nil
//     (nil encodes as null, which the schemas reject).
//   - required, nullable: pointer, slice, map or json.RawMessage (nil encodes as null).
//   - optional, not nullable: pointer, slice or map with `omitzero` (or a string with `omitempty`
//     where the empty string is not a valid value).
//   - optional and nullable: Optional[T] with `omitzero` (absent, null or a value).
//   - ACP payloads (ContentBlock, SessionUpdate, ToolCallUpdate, …) are json.RawMessage aliases:
//     they follow the vendored ACP schema (contracts/schema/vendor/acp-schema-v1.39.0.json) and are
//     relayed unchanged, unknown fields included.
//
// Readers ignore unknown fields and unknown message types (contracts/DECISIONS.md D-1); writers send
// exactly the declared fields. Encode with Marshal (no HTML escaping): event contentHash values are
// computed over the bytes the emitter sends.
package contract
