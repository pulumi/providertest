# Golden Provider RPC Replay Trace Testing

## Problem

Provider repositories often keep live integration tests because the original
regression was discovered through a full Pulumi program. Many of those tests do
not need cloud-side behavior on every run. The behavior under test often lives
in a provider RPC such as `CheckConfig`, `Configure`, `Check`, or `Diff`.

This is related to snapshot testing, but it is not ordinary one-sided snapshot
comparison. A replay trace pins both sides of a provider RPC:

- the recorded request is the replay input
- the recorded response is the replay expectation

Normal test runs replay the recorded request against the current provider and
compare the current response with the recorded response. If behavior changes,
the test fails. A human then decides whether the provider changed incorrectly or
whether a credentialed recording workflow should refresh the fixture.

For Pulumi providers, the durable artifact should be a filtered provider RPC
trace, not a full Pulumi engine transcript.

## Goals

- Make recorded provider RPC traffic easy to load, filter, inspect, assert, and
  replay.
- Support golden-file style tests for selected provider methods.
- Let tests assert precise provider behavior, such as a `Diff` path or `Check`
  response field, instead of only asserting that replay succeeded.
- Make the fixture's role explicit: request assertions validate the recorded
  scenario, response assertions validate the recorded oracle, and replay checks
  the current provider against that pinned input and expected output.
- Support unstable values through generic property-path transforms and pattern
  matching instead of forcing strict byte-for-byte equality.
- Keep provider-specific fixture acquisition, credentials, and normalization
  outside the generic library.

## Non-goals

- Do not replace all live provider tests.
- Do not define one global fixture directory layout for every provider
  repository.
- Do not encode AWS-specific config rewriting, credentials, or fixture naming in
  `providertest`.
- Do not snapshot full engine transcripts by default. The primary oracle should
  be selected provider RPC traffic.
- Do not automatically accept fixture updates. Fixture refresh should remain an
  explicit action.
- Do not make mutating RPC replay look safe by default.

## Existing Building Blocks

`providertest` already has most of the low-level pieces:

- `grpclog` loads, parses, sanitizes, filters, typed-decodes, and writes gRPC
  logs.
- `pulumitest.GrpcLog` retrieves the current stack's captured gRPC log.
- `replay.Replay`, `replay.ReplaySequence`, and `replay.ReplayFile` execute
  captured provider RPCs against a provider server.
- `replay.AssertJSONMatchesPattern` supports wildcard-oriented JSON matching.
- `providers.ReplayInvokes` intercepts invoke calls for upgrade tests.

The missing layer is an ergonomic trace API that combines loading, selection,
path assertions, transforms, safe fixture writing, and replay.

## Chosen Design

The first upstream package should be a new package, tentatively named
`rpctrace`. It should not live inside `grpclog` or `replay` because it combines
both concerns:

- `grpclog` owns the Pulumi debug log format.
- `replay` owns executing recorded RPC entries against a provider server.
- `rpctrace` owns query, assertion, transforms, fixture policy helpers, and
  replay orchestration over selected entries.

The canonical on-disk fixture format should be newline-delimited JSON, matching
`grpclog.Marshal` and `grpclog.LoadLog`. The package should also read JSON
arrays for compatibility with existing prototypes and `replay.ReplaySequence`,
but writes should default to newline-delimited JSON.

The base representation should be an `rpctrace.Entry` that preserves the replay
log fields needed for both successful and failing RPCs:

```go
type Entry struct {
    Method   string
    Request  json.RawMessage
    Response json.RawMessage
    Errors   []string
    Progress string
}
```

This deliberately mirrors the replay log format rather than the current
`grpclog.GrpcLogEntry` shape, because provider failures are represented by an
`errors` array. Dropping that array would make error-case traces impossible to
use as golden expectations.

The first implementation should also extend `grpclog.GrpcLogEntry` and
`grpclog.LoadLog` to preserve `Errors []string`. Without that, traces recorded
through `pulumitest.GrpcLog` cannot preserve failing RPC expectations even if
`rpctrace.Load` can parse them directly from disk.

Typed protobuf views can be added later, but raw request and response JSON
should remain the source of truth so fixtures preserve unknown request/response
fields.

## Conceptual Model

A golden provider RPC replay test has two modes.

Normal mode:

1. Load a committed or generated `grpc.json` fixture.
2. Filter it to the provider methods that form the oracle.
3. Assert important request paths to prove the fixture captures the intended
   scenario.
4. Assert important response paths to prove the fixture encodes the intended
   provider behavior.
5. Replay the selected recorded requests against the current provider.
6. Compare current provider responses with recorded responses using the existing
   JSON pattern matcher.
7. Fail if current behavior differs from the fixture or from explicit
   assertions.

Record mode:

1. Run the real Pulumi scenario with `PULUMI_DEBUG_GRPC` enabled.
2. Sanitize secrets.
3. Filter out irrelevant traffic.
4. Apply generic and provider-local transforms that preserve replay semantics.
5. Write the golden fixture as newline-delimited JSON.
6. Refuse to overwrite an existing fixture unless explicitly requested.

The generic library should make normal mode strong and concise. Provider
repositories should own record mode because recording depends on local provider
binaries, fixture layout, cloud credentials, stack export policy, and cleanup
rules.

## Proposed API Shape

```go
trace := rpctrace.Load(t, "testdata/replay/my-case/grpc.json").
    OnlyMethods(grpclog.Configure, grpclog.Diff)

diff := trace.ForURN("urn:pulumi:test::proj::aws:sqs/queue:Queue::queue").Diff()
diff.Request("oldInputs.region").Equals("us-east-1")
diff.Request("news.region").Equals("us-west-1")
diff.Response("detailedDiff.__meta.kind").Equals("UPDATE_REPLACE")
diff.HasReplacement("__meta")

trace.Replay(providerServer)
```

Core types:

```go
type Trace struct {
    // selected raw rpctrace entries
}

type ResourceTrace struct {
    // a resource selector bound to a trace
}

type Call struct {
    // one selected RPC entry
}

type ValueAssertion struct {
    // assertion target for a Pulumi property path in a request or response
}
```

Loading and filtering:

```go
func Load(t *testing.T, path string) *Trace
func Parse(t *testing.T, bytes []byte) *Trace
func FromGrpcLog(t *testing.T, log *grpclog.GrpcLog) *Trace

func (tr *Trace) OnlyMethods(methods ...grpclog.Method) *Trace
func (tr *Trace) Where(fn func(Entry) bool) *Trace
func (tr *Trace) Entries() []Entry
func (tr *Trace) Replay(server pulumirpc.ResourceProviderServer, opts ...ReplayOption)
```

`Trace` should use `*testing.T` until the lower-level `replay` package is
widened from `*testing.T` to `testing.TB`. A trace is bound to the `*testing.T`
used at creation time for selector, path-assertion, and replay failures. It
should be created inside the test or subtest that owns its assertions and should
not be shared across parallel subtests.

Resource selection:

```go
func (tr *Trace) ForURN(urn string) *ResourceTrace
func (tr *Trace) ForResource(typeToken, logicalName string) *ResourceTrace
func (tr *Trace) ForResourceWhere(fn func(urn string) bool) *ResourceTrace
```

`ForURN` should be the preferred selector in docs and examples. `ForResource`
is a convenience for small fixtures, but singular method selectors must fail if
the selector matches more than one resource or more than one call.

Method selection:

```go
type Calls []*Call

func (cs Calls) One() *Call
func (cs Calls) First() *Call
func (cs Calls) Last() *Call
func (cs Calls) At(index int) *Call

func (tr *Trace) Configure() *Call
func (tr *Trace) Configures() Calls
func (tr *Trace) DiffConfig() *Call
func (tr *Trace) DiffConfigs() Calls

func (r *ResourceTrace) Check() *Call
func (r *ResourceTrace) Checks() Calls
func (r *ResourceTrace) Diff() *Call
func (r *ResourceTrace) Diffs() Calls
func (r *ResourceTrace) Read() *Call
func (r *ResourceTrace) Reads() Calls
```

`Check`, `Diff`, `Configure`, and `DiffConfig` should be the first supported
convenience methods. `Read` is useful for refresh/import assertions but should
be documented as potentially provider-specific. `Create`, `Update`, and
`Delete` should not be first-class convenience methods in the initial API.
Singular selectors are strict aliases for the plural selector plus `One()`.
They fail if there are zero or multiple matching calls. Multi-phase recordings
that naturally include repeated `Configure`, `Check`, or `Diff` calls should use
the plural selector plus `First`, `Last`, or `At`.

`Calls.First`, `Calls.Last`, and `Calls.At` should fail the test on empty or
out-of-range call sets rather than returning nil.

Request and response assertions:

```go
func (c *Call) Request(path string) *ValueAssertion
func (c *Call) Response(path string) *ValueAssertion
func (c *Call) News(path string) *ValueAssertion
func (c *Call) Olds(path string) *ValueAssertion
func (c *Call) OldInputs(path string) *ValueAssertion
func (c *Call) ResponseInput(path string) *ValueAssertion

func (c *Call) DetailedDiffKind(path string) *ValueAssertion
func (c *Call) DetailedDiffAbsent(path string)
func (c *Call) HasNoChanges()
func (c *Call) HasUpdate()
func (c *Call) HasReplacement(path string)
```

`News`, `Olds`, and `OldInputs` are aliases over recorded request paths. Their
documentation must state that they validate the fixture input, not live provider
output.

Value assertions:

```go
func (a *ValueAssertion) Equals(expected any)
func (a *ValueAssertion) JSONEquals(expected string)
func (a *ValueAssertion) Contains(expected string)
func (a *ValueAssertion) ContainsElement(expected any)
func (a *ValueAssertion) MatchesRegexp(expr string)
func (a *ValueAssertion) Len(expected int)
func (a *ValueAssertion) Absent()
func (a *ValueAssertion) MatchesPattern(pattern json.RawMessage)
```

Request and response assertion paths should use Pulumi `property.Path` syntax
applied to decoded request and response JSON:

- Dot-separated object fields: `news.region`
- Array indexes: `parameters[0].value`
- Bracket-quoted object keys for keys containing `.`, `[`, `]`, or quotes:
  `detailedDiff["ingress[0].description"].kind`
- Backslash escapes inside bracket-quoted keys.

`DetailedDiffKind(path)` and `DetailedDiffAbsent(path)` take a provider property
path as a literal `detailedDiff` map key, not as nested request/response path syntax. For
example, `DetailedDiffKind("ingress[0].description")` looks up
`response.detailedDiff["ingress[0].description"].kind`.

## Replay Safety

Replay sends recorded requests to a provider implementation. Some provider RPCs
can contact cloud APIs or side-effect when replayed against a real provider.

Default replay should allow only non-mutating methods that are commonly useful
for provider-owned regression tests:

- `CheckConfig`
- `DiffConfig`
- `Configure`
- `Check`
- `Diff`

This is not a guarantee that replay will avoid network calls. `Configure` can
validate credentials, `Check` can run provider-specific validation, and `Diff`
can run provider hooks that call upstream APIs. Provider repositories remain
responsible for configuring the provider or normalizing requests so default
replay is actually credential-free in their tests.

`Read` should be opt-in because it can contact cloud APIs. `Invoke` should also
be opt-in because it commonly contacts cloud APIs, even though it is not a
mutation. `Create`, `Update`, and `Delete` should be rejected by default and
require explicit side-effect opt-in:

```go
trace.Replay(providerServer)
trace.Replay(providerServer, rpctrace.AllowRead())
trace.Replay(providerServer, rpctrace.AllowInvoke())
trace.Replay(providerServer, rpctrace.AllowSideEffects())
```

The API should fail before replaying if the selected trace contains disallowed
methods. Other provider methods supported by the low-level `replay` package,
such as `Call`, `Construct`, `Attach`, `GetSchema`, `GetMapping`, `Handshake`,
and `Cancel`, should be rejected by default in the initial API unless a later
design adds explicit method-specific opt-ins.

## Unknowns and Unstable Values

Unknowns and nondeterministic values are expected. They should be handled in
three ways:

1. Prefer path-level assertions for the fields that matter.
2. Use JSON pattern matching for full response replay, including wildcards for
   intentionally unstable values.
3. Transform recorded entries only in ways that preserve the meaning of the
   replayed request and expected response.

The generic API should not know that a field is an AWS account ID, an access
key, a generated name, or a region derived from local environment. It should
provide generic property-path transforms that downstream packages can compose,
while keeping provider-specific request rewriting in provider repositories.

Generic transforms:

```go
type EntryTransform func(Entry) (Entry, error)

func (tr *Trace) Transform(transforms ...EntryTransform) *Trace

func ReplaceRequest(path string, value any) EntryTransform
func SetRequest(path string, value any) EntryTransform
func RemoveRequest(path string) EntryTransform
func ReplaceResponse(path string, value any) EntryTransform
func SetResponse(path string, value any) EntryTransform
func RemoveResponse(path string) EntryTransform
func WildcardResponse(path string) EntryTransform
```

Request transforms are replay input transforms. They must produce a valid
provider request. The generic package should not provide request-side wildcard
or redact transforms because those are likely to corrupt replay input.
Provider-specific request transforms, such as replacing recorded cloud
credentials with valid test credentials plus skip-validation flags, should live
in provider repositories.

Response transforms change the recorded expectation. They do not change provider
input, but they should still be narrowly scoped so the fixture remains useful.

`Transform` should return a copy of the trace rather than mutating the receiver.
Transform inputs and outputs must deep-copy `json.RawMessage` byte slices when
they are reused. A pure `Entry -> Entry` transform shape keeps in-place mutation
from accidentally corrupting a trace used elsewhere in the same test.

## Fixture Format

Canonical write format:

- newline-delimited JSON
- one `rpctrace.Entry` per line
- same line-oriented shape as `grpclog.LoadLog` consumes
- preserves replay `errors` fields

Read support:

- newline-delimited JSON
- JSON array of log entries

Replay support should not require marshaling selected entries into a JSON array.
`Trace.Replay` can iterate selected entries directly and delegate each entry to
the lower-level replay machinery.

Safe write helper:

```go
type WriteOptions struct {
    Overwrite bool
    SkipSanitize bool
}

func (tr *Trace) WriteFile(path string, opts WriteOptions)
```

`WriteFile` should sanitize by default. Raw unsanitized writes should require
an explicit `SkipSanitize` opt-out or a separate unsafe helper. `WriteFile`
should not define environment variable names for record mode. That policy
belongs in provider repositories.

Sanitization must not introduce placeholder request values that make the fixture
unreplayable. If a request contains secrets that must be changed before commit,
the provider repository should replace them with replay-valid test values before
writing or avoid replaying that method from the committed fixture.

## Fixture Update Policy

The library should support golden-file testing without silently updating
fixtures.

Recommended downstream policy:

- Normal test runs load existing fixtures and fail on behavior changes.
- Record mode is opt-in through a repo-owned environment variable or test flag.
- Existing fixtures are not overwritten unless an explicit overwrite flag is
  set.
- Writes sanitize by default; unsanitized fixture writes require explicit opt
  out and should not be used for committed fixtures.
- Request transforms used for committed fixtures must preserve replay-valid
  provider input.
- Fixture changes are reviewed like code changes.
- If replay fails because the golden trace is stale, the fix is either a code
  fix or a credentialed recording run that updates the fixture.

Wildcards and transforms should be narrowly scoped. A fixture that wildcards an
entire response no longer provides a meaningful stale-trace signal.

## Recording Helpers

The first upstream step should not move provider-specific record orchestration
into `providertest`. A later step could add small generic helpers for common
recording tasks if multiple providers converge on the same shape.

Possible future helpers:

```go
func RecordPreview(t *testing.T, pt *pulumitest.PulumiTest, opts ...RecordOption) *Trace
func RecordUpdatePreview(t *testing.T, pt *pulumitest.PulumiTest, update func(*pulumitest.PulumiTest), opts ...RecordOption) *Trace
```

These should remain thin wrappers around `pulumitest` and `grpclog`. They should
not manage cloud credentials, provider-specific config rewriting, or live
resource cleanup policy.

## Matching Semantics

Golden replay traces differ from plain file snapshots because the fixture is
both input and expectation.

For each selected provider RPC:

1. The recorded request is sent to the current provider implementation.
2. The current response is compared with the recorded response using
   `replay.AssertJSONMatchesPattern`.
3. Test-specific assertions inspect recorded request and response paths to prove
   the intended invariant.

This gives better signal than a raw file diff. A raw diff can show that a trace
changed, but it does not say whether the important provider behavior changed.
The explicit assertions make the oracle clear.

## Immutability and Test Ownership

Trace transformation methods should not mutate the receiver:

- `OnlyMethods`
- `Where`
- `ForURN`
- `ForResource`
- `Transform`

Each method should return a new value or selector over a copied entry slice.
`Transform` must additionally deep-copy `json.RawMessage` byte slices before
passing entries through transforms. This keeps a base trace reusable for
multiple focused assertions in one test.

Because `Trace` captures a `*testing.T`, a trace should be created inside the
test or subtest that owns its assertions. Sharing a trace across parallel
subtests is unsupported unless a later implementation removes captured test
state from selectors and assertions.

## What Belongs Upstream

Good upstream candidates:

- Extending `grpclog.GrpcLogEntry` to preserve replay `errors` fields.
- Provider RPC trace loading from `grpclog`.
- Reading newline-delimited JSON and JSON array fixtures.
- Writing newline-delimited JSON fixtures.
- Preserving replay `errors` fields for failure-case RPCs.
- Method filtering.
- Resource selection by full URN, type token/name convenience, and predicates.
- Singular and plural method selectors with strict ambiguity failures.
- Pulumi property path assertions over request and response bodies.
- Diff-specific helpers.
- Replay of selected safe calls through existing `replay` machinery.
- Explicit opt-in for replaying `Read`, `Invoke`, or mutating methods.
- Generic safe fixture writing.
- Generic property-path transforms that do not corrupt replay input.

Provider-local responsibilities:

- Choosing which live tests are eligible for replay.
- Running the live scenario that records the fixture.
- Local provider binary or SDK wiring.
- Credential setup and credential redaction policy.
- Provider-specific request mutation for replay.
- Provider-specific fixture paths and refresh commands.
- Deciding when a fixture diff requires a full live rerun.

## Implementation Slices

Slice 1 should prove the core API without migrating a downstream provider:

1. Extend `grpclog.GrpcLogEntry` and `grpclog.LoadLog` to preserve `Errors`.
2. Add a new `rpctrace` package backed by raw `rpctrace.Entry`.
3. Implement load/parse support for newline-delimited JSON and JSON arrays.
4. Preserve replay `errors` fields when loading and replaying entries.
5. Implement method filtering and full-URN resource selection.
6. Implement `Calls` plus strict singular helpers for `Check`, `Diff`,
   `Configure`, and `DiffConfig`.
7. Implement the documented Pulumi property path syntax and diff helpers.
8. Implement `Trace.Replay` for the default non-mutating method set.
9. Test the package with side-effect-free or mock provider fixtures, including
   at least one error-case replay fixture.
10. Update `README.md` with a short "Golden RPC replay trace tests" section.

Slice 2 should add fixture maintenance helpers:

1. Implement canonical newline-delimited JSON writes with overwrite protection.
2. Sanitize writes by default, with explicit unsafe opt-out.
3. Add explicit `AllowRead`, `AllowInvoke`, and `AllowSideEffects` replay
   options.
4. Add a small set of pure generic property-path transforms, limited to
   replay-valid request replacement and response expectation updates.

Slice 3 should migrate a real provider consumer:

1. Update `pulumi-aws` to consume the new package while keeping recording and
   AWS normalization local.
2. Use the migration to validate whether the convenience API is sufficient
   before adding broader provider-recording helpers.

## Deferred Questions

- Should typed protobuf views be added as optional helpers after the raw JSON
  API lands?
- Should the documented path syntax later grow into a fuller JSONPath
  implementation?
- Should a later comparison-normalization hook normalize both expected and
  actual responses symmetrically before pattern matching?
- Should common bridge-specific helpers exist later, or should bridge-specific
  interpretation stay outside this library?
- Should generic record helpers be added once more than one provider repo has
  converged on the same recording shape?

## Success Criteria

- A provider repo can replace a narrow live provider-owned test with a golden
  RPC replay trace test that runs without cloud credentials when the selected
  non-mutating provider RPCs are themselves configured not to contact cloud
  APIs.
- The test reads like the behavior being protected, not like raw JSON plumbing.
- Stale traces fail loudly unless the fixture narrowly and intentionally
  wildcarded or transformed the changed path.
- Unknown and generated values can be handled without weakening the entire
  fixture.
- AWS-specific credential and fixture policy remains outside the generic
  library.
