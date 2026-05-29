// Package rpctrace loads, selects, asserts, and replays selected provider RPC
// calls from Pulumi gRPC log fixtures.
//
// A trace pins a recorded request as replay input and a recorded response or
// error list as the expected provider behavior. Replay is intentionally
// fail-closed: by default, Trace.Replay only allows CheckConfig, DiffConfig,
// Configure, Check, and Diff entries. Methods that commonly read from or mutate
// external systems, such as Read, Invoke, Create, Update, and Delete, are
// rejected by default. The default allowlist is not a network-safety guarantee:
// provider implementations may still validate credentials or run provider hooks
// from Configure, Check, or Diff. Read, Invoke, and mutating RPCs require
// explicit replay options.
//
// Request and response assertions use Pulumi property path syntax, applied to
// decoded request and response JSON:
//
//   - Dot-separated object fields: news.region
//   - Array indexes: parameters[0].value
//   - Bracket-quoted object keys for keys containing '.', '[', ']', or quotes:
//     detailedDiff["ingress[0].description"].kind
//   - Backslash escapes inside bracket-quoted keys.
//
// DetailedDiffKind and DetailedDiffAbsent take a provider property path as a
// literal detailedDiff map key, not as nested request/response path syntax.
//
// Trace.WriteFile writes canonical newline-delimited JSON fixtures, sanitizing
// Pulumi secret values by default and refusing to overwrite an existing fixture
// unless requested. Trace.Transform applies pure entry transforms over copies of
// trace entries so a loaded trace can be reused by multiple assertions.
package rpctrace
