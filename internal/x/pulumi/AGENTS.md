# `internal/x/pulumi`

Temporary compatibility shim porting `github.com/pulumi/pulumi/pkg/v3` diff-translation, event-correlation, and wire-decoding logic so `providertest` stays `sdk/v3`-only without depending on `pulumi/pkg/v3`.

## Rules for agents

- **Match Pulumi CLI 1-to-1:** Replicate upstream CLI behavior exactly — including quirks or bugs (e.g., output-only `DetailedDiff` collapses, parent `DetailedDiff` not filtering descendant `HideDiffs`). Do not add provider-specific workarounds.
  - Upstream counterparts: `pkg/resource/stack/deployment.go`, `pkg/engine/detailedDiff.go`, `pkg/backend/display/diff.go`, `pkg/backend/display/object_diff.go`.
- **Keep it disposable:** Do not place permanent `providertest` APIs, matchers, or assertions here — those belong in `pulumitest/plandiff` and `pulumitest/assertdiff`. Delete this entire directory once `pulumi/pulumi#24263` lands and `providertest` can consume structured diffs directly from engine events.
- **Secrets:** Real `--event-log` streams always blind secrets via `config.BlindingCrypter` (`ciphertext: "[secret]"`).
