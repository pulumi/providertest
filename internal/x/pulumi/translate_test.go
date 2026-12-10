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

package pulumi

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/archive"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/asset"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/sig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeURN(typ, name string) string {
	return "urn:pulumi:dev::proj::" + typ + "::" + name
}

func TestTranslateStep_DetailedDiffNilVsEmpty(t *testing.T) {
	t.Parallel()

	t.Run("nil DetailedDiff falls back to input map diff", func(t *testing.T) {
		md := apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  makeURN("aws:s3/bucket:Bucket", "b"),
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{"bucket": "old-name"},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{"bucket": "new-name"},
			},
			DetailedDiff: nil,
		}
		diff, hidden := TranslateStep(md, false)
		require.NotNil(t, diff)
		assert.Empty(t, hidden)
		require.Contains(t, diff.Updates, resource.PropertyKey("bucket"))
		assert.Equal(t, "old-name", diff.Updates["bucket"].Old.StringValue())
		assert.Equal(t, "new-name", diff.Updates["bucket"].New.StringValue())
	})

	t.Run("empty non-nil DetailedDiff yields nil ObjectDiff", func(t *testing.T) {
		md := apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  makeURN("aws:s3/bucket:Bucket", "b"),
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{"bucket": "old-name"},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{"bucket": "new-name"},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{},
		}
		diff, hidden := TranslateStep(md, false)
		assert.Nil(t, diff)
		assert.Empty(t, hidden)
	})
}

func TestTranslateStep_OutputOnlyProperties(t *testing.T) {
	t.Parallel()

	urn := makeURN("aws:s3/bucket:Bucket", "myBucket")

	t.Run("nested output-only map diff collapses to parent Delete matching CLI", func(t *testing.T) {
		md := apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  urn,
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{"tags": map[string]any{"app": "web"}},
				Outputs: map[string]any{
					"tags": map[string]any{"app": "web"},
					"tagsAll": map[string]any{
						"app": "web",
						"env": "dev",
						"old": "gone",
					},
				},
			},
			New: &apitype.StepEventStateMetadata{
				// Output-only tagsAll is omitted from New.Inputs.
				Inputs: map[string]any{"tags": map[string]any{"app": "web"}},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"tagsAll.team": {Kind: apitype.DiffAdd, InputDiff: false},
				"tagsAll.env":  {Kind: apitype.DiffUpdate, InputDiff: false},
				"tagsAll.old":  {Kind: apitype.DiffDelete, InputDiff: false},
			},
		}

		diff, _ := TranslateStep(md, false)
		require.NotNil(t, diff)
		assert.NotContains(t, diff.Updates, resource.PropertyKey("tagsAll"))
		require.Contains(t, diff.Deletes, resource.PropertyKey("tagsAll"))
		deleted := diff.Deletes["tagsAll"].ObjectValue()
		assert.Equal(t, "web", deleted["app"].StringValue())
		assert.Equal(t, "dev", deleted["env"].StringValue())
		assert.Equal(t, "gone", deleted["old"].StringValue())
	})

	t.Run("leaf output-only update produces null new value matching CLI", func(t *testing.T) {
		md := apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  urn,
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs:  map[string]any{},
				Outputs: map[string]any{"tagsAll": map[string]any{"env": "dev"}},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"tagsAll": {Kind: apitype.DiffUpdate, InputDiff: false},
			},
		}

		diff, _ := TranslateStep(md, false)
		require.NotNil(t, diff)
		require.Contains(t, diff.Updates, resource.PropertyKey("tagsAll"))
		upd := diff.Updates["tagsAll"]
		assert.True(t, upd.New.IsNull(), "upstream TranslateDetailedDiff leaves New as null when absent from New.Inputs")
	})

	t.Run("leaf output-only delete preserves old value", func(t *testing.T) {
		md := apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  urn,
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs:  map[string]any{},
				Outputs: map[string]any{"tagsAll": map[string]any{"env": "dev"}},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"tagsAll": {Kind: apitype.DiffDelete, InputDiff: false},
			},
		}

		diff, _ := TranslateStep(md, false)
		require.NotNil(t, diff)
		require.Contains(t, diff.Deletes, resource.PropertyKey("tagsAll"))
		assert.Equal(t, "dev", diff.Deletes["tagsAll"].ObjectValue()["env"].StringValue())
	})
}

func TestTranslateStep_InputDiffAndHideDiffsAndArrays(t *testing.T) {
	t.Parallel()

	urn := makeURN("aws:s3/bucket:Bucket", "b")
	md := apitype.StepEventMetadata{
		Op:   apitype.OpUpdate,
		URN:  urn,
		Type: "aws:s3/bucket:Bucket",
		Old: &apitype.StepEventStateMetadata{
			Inputs: map[string]any{
				"name":   "in-old",
				"secret": map[string]any{sig.Key: sig.Secret, "plaintext": "top-secret-old"},
				"rules":  []any{map[string]any{"port": float64(80)}},
				"tags": map[string]any{
					"aws:cloudformation:stack-name": "old-stack",
				},
			},
			Outputs: map[string]any{
				"name":   "out-old",
				"secret": map[string]any{sig.Key: sig.Secret, "plaintext": "top-secret-old"},
				"rules":  []any{map[string]any{"port": float64(80)}},
				"tags": map[string]any{
					"aws:cloudformation:stack-name": "old-stack",
				},
			},
		},
		New: &apitype.StepEventStateMetadata{
			Inputs: map[string]any{
				"name":   "in-new",
				"secret": map[string]any{sig.Key: sig.Secret, "plaintext": "top-secret-new"},
				"rules":  []any{map[string]any{"port": float64(443)}},
				"tags": map[string]any{
					"aws:cloudformation:stack-name": plugin.UnknownStringValue,
				},
				"hidden": "new-hidden",
			},
			HideDiffs: []resource.PropertyPath{{"hidden"}},
		},
		DetailedDiff: map[string]apitype.PropertyDiff{
			"name":   {Kind: apitype.DiffUpdate, InputDiff: true},
			"secret": {Kind: apitype.DiffUpdate, InputDiff: true},
			"hidden": {Kind: apitype.DiffAdd, InputDiff: true},
			"rules[0].port": {
				Kind:      apitype.DiffUpdateReplace,
				InputDiff: true,
			},
			`tags["aws:cloudformation:stack-name"]`: {
				Kind:      apitype.DiffUpdate,
				InputDiff: false,
			},
		},
	}

	diff, hidden := TranslateStep(md, false)
	require.NotNil(t, diff)
	assert.Equal(t, []resource.PropertyPath{{"hidden"}}, hidden)
	assert.NotContains(t, diff.Adds, resource.PropertyKey("hidden"))
	assert.Equal(t, "in-old", diff.Updates["name"].Old.StringValue())
	assert.Equal(t, "in-new", diff.Updates["name"].New.StringValue())
	require.Contains(t, diff.Updates, resource.PropertyKey("rules"))
	require.NotNil(t, diff.Updates["rules"].Array)
	assert.Equal(t, float64(80), diff.Updates["rules"].Array.Updates[0].Object.Updates["port"].Old.NumberValue())
	assert.Equal(t, float64(443), diff.Updates["rules"].Array.Updates[0].Object.Updates["port"].New.NumberValue())
	require.Contains(t, diff.Updates, resource.PropertyKey("tags"))
	assert.True(t, diff.Updates["tags"].Object.Updates["aws:cloudformation:stack-name"].New.IsComputed())
}

func TestTranslateStep_HideDiffsWithoutDetailedDiff(t *testing.T) {
	t.Parallel()

	md := apitype.StepEventMetadata{
		Op:   apitype.OpUpdate,
		URN:  makeURN("aws:s3/bucket:Bucket", "b"),
		Type: "aws:s3/bucket:Bucket",
		Old: &apitype.StepEventStateMetadata{
			Inputs: map[string]any{"a": "1", "secretField": "x"},
		},
		New: &apitype.StepEventStateMetadata{
			Inputs:    map[string]any{"a": "2", "secretField": "y"},
			HideDiffs: []resource.PropertyPath{{"secretField"}},
		},
	}

	diff, hidden := TranslateStep(md, false)
	require.NotNil(t, diff)
	assert.Equal(t, []resource.PropertyPath{{"secretField"}}, hidden)
	assert.Contains(t, diff.Updates, resource.PropertyKey("a"))
	assert.NotContains(t, diff.Updates, resource.PropertyKey("secretField"))
}

func TestTranslateStep_HideDiffsClearedInNewState(t *testing.T) {
	t.Parallel()

	md := apitype.StepEventMetadata{
		Op:   apitype.OpUpdate,
		URN:  makeURN("aws:s3/bucket:Bucket", "b"),
		Type: "aws:s3/bucket:Bucket",
		Old: &apitype.StepEventStateMetadata{
			Inputs:    map[string]any{"secretField": "x"},
			HideDiffs: []resource.PropertyPath{{"secretField"}},
		},
		New: &apitype.StepEventStateMetadata{
			Inputs:    map[string]any{"secretField": "y"},
			HideDiffs: nil,
		},
		DetailedDiff: map[string]apitype.PropertyDiff{
			"secretField": {Kind: apitype.DiffUpdate, InputDiff: true},
		},
	}

	diff, hidden := TranslateStep(md, false)
	require.NotNil(t, diff)
	assert.Empty(t, hidden)
	require.Contains(t, diff.Updates, resource.PropertyKey("secretField"))
	assert.Equal(t, "x", diff.Updates["secretField"].Old.StringValue())
	assert.Equal(t, "y", diff.Updates["secretField"].New.StringValue())
}

func TestDecodePropertyMap(t *testing.T) {
	t.Parallel()

	wantAsset, err := asset.FromText("hello")
	require.NoError(t, err)
	archiveDir := t.TempDir()
	wantArchive, err := archive.FromPath(archiveDir)
	require.NoError(t, err)
	refURN := makeURN("aws:s3/bucket:Bucket", "target")

	m := DecodePropertyMap(map[string]any{
		"unknownStr": plugin.UnknownStringValue,
		"outputUnknown": map[string]any{
			sig.Key: sig.OutputValue,
		},
		"outputKnown": map[string]any{
			sig.Key: sig.OutputValue,
			"value": "resolved",
		},
		"outputSecret": map[string]any{
			sig.Key:  sig.OutputValue,
			"value":  "hidden-value",
			"secret": true,
		},
		"secretString": map[string]any{
			sig.Key:     sig.Secret,
			"plaintext": `"s3cr3t"`,
		},
		"secretNumber": map[string]any{
			sig.Key:     sig.Secret,
			"plaintext": `42`,
		},
		"secretBool": map[string]any{
			sig.Key:     sig.Secret,
			"plaintext": `true`,
		},
		"secretArray": map[string]any{
			sig.Key:     sig.Secret,
			"plaintext": `[1, 2]`,
		},
		"secretObject": map[string]any{
			sig.Key:     sig.Secret,
			"plaintext": `{"k": "v"}`,
		},
		"secretUnknown": map[string]any{
			sig.Key:     sig.Secret,
			"plaintext": strconv.Quote(plugin.UnknownStringValue),
		},
		"secretBare": map[string]any{
			sig.Key: sig.Secret,
		},
		"num": json.Number("42"),
		"codeAsset": map[string]any{
			sig.Key: sig.AssetSig,
			"text":  "hello",
			"hash":  wantAsset.Hash,
		},
		"codeArchive": map[string]any{
			sig.Key: sig.ArchiveSig,
			"path":  archiveDir,
			"hash":  wantArchive.Hash,
		},
		"ref": map[string]any{
			sig.Key:          sig.ResourceReference,
			"urn":            refURN,
			"id":             "target-id",
			"packageVersion": "6.0.0",
		},
	})

	assert.True(t, m["unknownStr"].IsComputed())
	assert.True(t, m["outputUnknown"].IsComputed())
	assert.Equal(t, "resolved", m["outputKnown"].StringValue())
	assert.True(t, m["outputSecret"].IsSecret())
	assert.Equal(t, "hidden-value", m["outputSecret"].SecretValue().Element.StringValue())
	assert.Equal(t, "s3cr3t", m["secretString"].SecretValue().Element.StringValue())
	assert.Equal(t, float64(42), m["secretNumber"].SecretValue().Element.NumberValue())
	assert.True(t, m["secretBool"].SecretValue().Element.BoolValue())
	assert.Len(t, m["secretArray"].SecretValue().Element.ArrayValue(), 2)
	assert.Equal(t, "v", m["secretObject"].SecretValue().Element.ObjectValue()["k"].StringValue())
	assert.True(t, m["secretUnknown"].SecretValue().Element.IsComputed())
	assert.True(t, m["secretBare"].IsSecret())
	assert.Equal(t, float64(42), m["num"].NumberValue())

	assert.True(t, m["codeAsset"].IsAsset())
	assert.Equal(t, wantAsset.Hash, m["codeAsset"].AssetValue().Hash)
	assert.True(t, m["codeArchive"].IsArchive())
	assert.Equal(t, wantArchive.Hash, m["codeArchive"].ArchiveValue().Hash)
	assert.True(t, m["ref"].IsResourceReference())
	assert.Equal(t, resource.URN(refURN), m["ref"].ResourceReferenceValue().URN)
	assert.Equal(t, "target-id", m["ref"].ResourceReferenceValue().ID.StringValue())

	// Updating an asset produces a single asset diff, not wire-format `.hash` leaf diffs.
	wantAsset2, err := asset.FromText("world")
	require.NoError(t, err)
	assetDiff, _ := TranslateStep(apitype.StepEventMetadata{
		Op:   apitype.OpUpdate,
		URN:  makeURN("aws:lambda/function:Function", "fn"),
		Type: "aws:lambda/function:Function",
		Old: &apitype.StepEventStateMetadata{
			Inputs: map[string]any{
				"code": map[string]any{sig.Key: sig.AssetSig, "text": "hello", "hash": wantAsset.Hash},
			},
		},
		New: &apitype.StepEventStateMetadata{
			Inputs: map[string]any{
				"code": map[string]any{sig.Key: sig.AssetSig, "text": "world", "hash": wantAsset2.Hash},
			},
		},
	}, false)
	require.NotNil(t, assetDiff)
	require.Contains(t, assetDiff.Updates, resource.PropertyKey("code"))
	assert.Nil(t, assetDiff.Updates["code"].Object)
	assert.True(t, assetDiff.Updates["code"].Old.IsAsset())
	assert.True(t, assetDiff.Updates["code"].New.IsAsset())
}

func TestTranslateStep_FallbackDiffsAndInternalKeys(t *testing.T) {
	t.Parallel()

	diff, _ := TranslateStep(apitype.StepEventMetadata{
		Op:    apitype.OpUpdate,
		URN:   makeURN("aws:s3/bucket:Bucket", "b"),
		Type:  "aws:s3/bucket:Bucket",
		Diffs: []string{"kept"},
		Old: &apitype.StepEventStateMetadata{
			Inputs: map[string]any{
				"kept":    map[string]any{"nested": "old"},
				"ignored": "old-ignored",
				"__meta":  "old-meta",
			},
		},
		New: &apitype.StepEventStateMetadata{
			Inputs: map[string]any{
				"kept":    map[string]any{"nested": "new"},
				"ignored": "new-ignored",
				"__meta":  "new-meta",
			},
		},
	}, false)

	require.NotNil(t, diff)
	assert.Contains(t, diff.Updates, resource.PropertyKey("kept"))
	assert.NotContains(t, diff.Updates, resource.PropertyKey("ignored"))
	assert.NotContains(t, diff.Updates, resource.PropertyKey("__meta"))
	require.NotNil(t, diff.Updates["kept"].Object)
	assert.Contains(t, diff.Updates["kept"].Object.Updates, resource.PropertyKey("nested"))

	refreshUnchanged, _ := TranslateStep(apitype.StepEventMetadata{
		Op:   apitype.OpRefresh,
		URN:  makeURN("aws:s3/bucket:Bucket", "b"),
		Type: "aws:s3/bucket:Bucket",
		Old: &apitype.StepEventStateMetadata{
			Outputs: map[string]any{"acl": "private", "__meta": "v1"},
		},
		New: &apitype.StepEventStateMetadata{
			Outputs: map[string]any{"acl": "private", "__meta": "v2"},
		},
	}, true)
	assert.Nil(t, refreshUnchanged)

	refreshIgnoresDiffsFilter, _ := TranslateStep(apitype.StepEventMetadata{
		Op:    apitype.OpRefresh,
		URN:   makeURN("aws:s3/bucket:Bucket", "b"),
		Type:  "aws:s3/bucket:Bucket",
		Diffs: []string{"acl"},
		Old: &apitype.StepEventStateMetadata{
			Outputs: map[string]any{"acl": "private", "region": "us-east-1", "__meta": "v1"},
		},
		New: &apitype.StepEventStateMetadata{
			Outputs: map[string]any{"acl": "private", "region": "us-west-2", "__meta": "v2"},
		},
	}, true)
	require.NotNil(t, refreshIgnoresDiffsFilter)
	assert.Contains(t, refreshIgnoresDiffsFilter.Updates, resource.PropertyKey("region"))
	assert.NotContains(t, refreshIgnoresDiffsFilter.Updates, resource.PropertyKey("__meta"))
}

func TestTranslateStep_OpSameIgnoresDetailedDiff(t *testing.T) {
	t.Parallel()

	diff, hidden := TranslateStep(apitype.StepEventMetadata{
		Op:   apitype.OpSame,
		URN:  makeURN("aws:s3/bucket:Bucket", "b"),
		Type: "aws:s3/bucket:Bucket",
		Old: &apitype.StepEventStateMetadata{
			Inputs:    map[string]any{"bucket": "old"},
			HideDiffs: []resource.PropertyPath{{"bucket"}},
		},
		New: &apitype.StepEventStateMetadata{
			Inputs:    map[string]any{"bucket": "new"},
			HideDiffs: []resource.PropertyPath{{"bucket"}},
		},
		DetailedDiff: map[string]apitype.PropertyDiff{
			"bucket": {Kind: apitype.DiffUpdate, InputDiff: true},
		},
	}, false)
	assert.Nil(t, diff)
	assert.Empty(t, hidden)
}

func TestTranslateStep_HideDiffsDescendantsOnParentDetailedDiff(t *testing.T) {
	t.Parallel()

	t.Run("parent DetailedDiff matches upstream CLI and does not filter descendant HideDiffs", func(t *testing.T) {
		diff, hidden := TranslateStep(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  makeURN("aws:s3/bucket:Bucket", "b"),
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"settings": map[string]any{"mode": "a", "token": "secret-1"},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"settings": map[string]any{"mode": "b", "token": "secret-2"},
				},
				HideDiffs: []resource.PropertyPath{{"settings", "token"}},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"settings": {Kind: apitype.DiffUpdate, InputDiff: true},
			},
		}, false)
		require.NotNil(t, diff)
		assert.Empty(t, hidden)
		settingsObj := diff.Updates["settings"].Object
		require.NotNil(t, settingsObj)
		assert.Contains(t, settingsObj.Updates, resource.PropertyKey("mode"))
		assert.Contains(t, settingsObj.Updates, resource.PropertyKey("token"))
	})

	t.Run("direct DetailedDiff entry matching HideDiffs is hidden", func(t *testing.T) {
		diff, hidden := TranslateStep(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  makeURN("aws:s3/bucket:Bucket", "b"),
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"settings": map[string]any{"token": "secret-1"},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"settings": map[string]any{"token": "secret-2"},
				},
				HideDiffs: []resource.PropertyPath{{"settings", "token"}},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"settings.token": {Kind: apitype.DiffUpdate, InputDiff: true},
			},
		}, false)
		assert.Nil(t, diff)
		assert.Equal(t, []resource.PropertyPath{{"settings", "token"}}, hidden)
	})
}

func TestCollectSteps_EventErrorsAndRefreshReclassification(t *testing.T) {
	t.Parallel()

	urn := makeURN("aws:s3/bucket:Bucket", "b")
	streamErr := errors.New("decode failed")
	steps, refreshes, errs := CollectSteps([]events.EngineEvent{
		{Error: streamErr},
		{
			EngineEvent: apitype.EngineEvent{
				ResourcePreEvent: &apitype.ResourcePreEvent{
					Metadata: apitype.StepEventMetadata{
						Op:   apitype.OpRefresh,
						URN:  urn,
						Type: "aws:s3/bucket:Bucket",
						Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
					},
				},
			},
		},
		{
			EngineEvent: apitype.EngineEvent{
				ResOutputsEvent: &apitype.ResOutputsEvent{
					Metadata: apitype.StepEventMetadata{
						Op:   apitype.OpRefresh,
						URN:  urn,
						Type: "aws:s3/bucket:Bucket",
						Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
						New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
					},
				},
			},
		},
	})

	assert.Empty(t, steps)
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], streamErr)
	require.Len(t, refreshes, 1)
	assert.Equal(t, apitype.OpSame, refreshes[0].Op)
	assert.True(t, refreshes[0].IsRefresh)
}
