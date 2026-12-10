// Copyright 2025, Pulumi Corporation.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package pulumi holds compatibility logic ported from github.com/pulumi/pulumi/pkg/v3
// that is not currently exposed by github.com/pulumi/pulumi/sdk/v3.
//
// This package exists solely so providertest can decode engine event property
// wire values and translate step diffs into user-visible *resource.ObjectDiff
// trees without adding a go.mod dependency on github.com/pulumi/pulumi/pkg/v3.
//
// Upstream counterparts in github.com/pulumi/pulumi/pkg/v3:
//   - decode.go:    pkg/resource/stack/deployment.go (wire secret/output/asset/archive/ref decoding)
//   - translate.go: pkg/engine/detailedDiff.go (TranslateDetailedDiff)
//     pkg/backend/display/diff.go / object_diff.go (diff filtering & fallback)
//   - events.go:    pkg/backend/display/diff.go (step pre/outputs event correlation)
//
// Note on secrets: Pulumi's `--event-log` (pkg/backend/display/display.go)
// always invokes ConvertEngineEvent(..., false) with config.BlindingCrypter, so
// secrets on real engine event streams arrive blinded (`ciphertext: "[secret]"`).
//
// Removal condition: once pulumi/pulumi exposes a supported SDK/engine diff
// payload on engine events (see pulumi/pulumi#24263) and providertest bumps its
// minimum pulumi/sdk/v3 version to include it, this entire package should be
// deleted and pulumitest/plandiff switched to consume that upstream API.
package pulumi
