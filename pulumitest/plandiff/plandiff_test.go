package plandiff

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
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

func makeResourcePreEvent(md apitype.StepEventMetadata) events.EngineEvent {
	return events.EngineEvent{
		EngineEvent: apitype.EngineEvent{
			ResourcePreEvent: &apitype.ResourcePreEvent{
				Metadata: md,
			},
		},
	}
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

	rd := resourceDiffFromMetadata(md, false)
	changes := rd.PropertyDiffs()
	require.Len(t, changes, 4)

	portChange, ok := rd.LookupProperty("rules[0].port")
	require.True(t, ok)
	assert.Equal(t, ChangeUpdate, portChange.Kind)
	assert.Equal(t, float64(80), portChange.Old.NumberValue())
	assert.Equal(t, float64(443), portChange.New.NumberValue())
	assert.True(t, portChange.Replaces)

	quotedChange, ok := rd.LookupProperty(`tags["aws:cloudformation:stack-name"]`)
	require.True(t, ok)
	assert.Equal(t, ChangeUpdate, quotedChange.Kind)
	assert.Equal(t, "old-stack", quotedChange.Old.StringValue())
	assert.True(t, IsUnknown(quotedChange.New))

	rendered := rd.String()
	assert.NotContains(t, rendered, "top-secret-old")
	assert.NotContains(t, rendered, "top-secret-new")
	assert.Contains(t, rendered, "[secret]")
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

func TestDecodeWireValuesAndMatchers(t *testing.T) {
	t.Parallel()

	m := decodePropertyMap(map[string]any{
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
	})

	assert.True(t, MatchesValue(m["unknownStr"], Unknown()))
	assert.True(t, MatchesValue(m["outputUnknown"], Unknown()))
	assert.True(t, MatchesValue(m["outputKnown"], "resolved"))
	assert.True(t, MatchesValue(m["outputSecret"], Secret()))
	assert.True(t, MatchesValue(m["outputSecret"], SecretValue("hidden-value")))
	assert.True(t, MatchesValue(m["secretString"], SecretValue("s3cr3t")))
	assert.True(t, MatchesValue(m["secretNumber"], SecretValue(42)))
	assert.True(t, MatchesValue(m["secretBool"], SecretValue(true)))
	assert.True(t, MatchesValue(m["secretArray"], SecretValue([]any{1, 2})))
	assert.True(t, MatchesValue(m["secretObject"], SecretValue(map[string]string{"k": "v"})))
	assert.True(t, MatchesValue(m["secretUnknown"], SecretValue(Unknown())))
	assert.True(t, MatchesValue(m["secretBare"], Secret()))
	assert.True(t, MatchesValue(m["num"], 42))
	assert.True(t, MatchesValue(m["unknownStr"], Any()))

	assert.Equal(t, "[secret]", FormatValue(m["secretString"]))
	assert.Equal(t, "[computed]", FormatValue(m["unknownStr"]))
	assert.False(t, strings.Contains(FormatValue(m["secretString"]), "s3cr3t"))

	matcher := SecretValue("super-secret-token")
	assert.NotContains(t, matcher.Describe(), "super-secret-token")
	assert.NotContains(t, FormatExpected(matcher), "super-secret-token")

	// Asset, Archive, and ResourceReference signatures decode to typed PropertyValues.
	wantAsset, err := asset.FromText("hello")
	require.NoError(t, err)
	archiveDir := t.TempDir()
	wantArchive, err := archive.FromPath(archiveDir)
	require.NoError(t, err)
	refURN := makeURN("aws:s3/bucket:Bucket", "target")

	signed := decodePropertyMap(map[string]any{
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
	assert.True(t, signed["codeAsset"].IsAsset())
	assert.True(t, MatchesValue(signed["codeAsset"], resource.NewAssetProperty(wantAsset)))
	assert.True(t, signed["codeArchive"].IsArchive())
	assert.True(t, MatchesValue(signed["codeArchive"], resource.NewArchiveProperty(wantArchive)))
	assert.True(t, signed["ref"].IsResourceReference())
	assert.Equal(t, resource.URN(refURN), signed["ref"].ResourceReferenceValue().URN)
	assert.Equal(t, "target-id", signed["ref"].ResourceReferenceValue().ID.StringValue())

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

	refreshDiff, _ := TranslateStep(apitype.StepEventMetadata{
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
	assert.Nil(t, refreshDiff)
}

func TestTranslateStep_HideDiffsDescendantsOnParentDetailedDiff(t *testing.T) {
	t.Parallel()

	t.Run("hides descendant while keeping sibling under expanded parent", func(t *testing.T) {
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
		assert.Equal(t, []resource.PropertyPath{{"settings", "token"}}, hidden)
		settingsObj := diff.Updates["settings"].Object
		require.NotNil(t, settingsObj)
		assert.Contains(t, settingsObj.Updates, resource.PropertyKey("mode"))
		assert.NotContains(t, settingsObj.Updates, resource.PropertyKey("token"))
	})

	t.Run("returns nil diff when only hidden descendant changed under parent", func(t *testing.T) {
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
				"settings": {Kind: apitype.DiffUpdate, InputDiff: true},
			},
		}, false)
		assert.Nil(t, diff)
		assert.Equal(t, []resource.PropertyPath{{"settings", "token"}}, hidden)
	})
}

func TestFromEvents_ReplaceAndLookup(t *testing.T) {
	t.Parallel()

	stackURN := makeURN("pulumi:pulumi:Stack", "proj-dev")
	provURN := makeURN("pulumi:providers:aws", "default")
	bucketURN := makeURN("aws:s3/bucket:Bucket", "myBucket")
	dupURN1 := makeURN("aws:s3/bucket:Bucket", "dup")
	dupURN2 := makeURN("aws:sqs/queue:Queue", "dup")

	evts := []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpSame,
			URN:  stackURN,
			Type: "pulumi:pulumi:Stack",
		}),
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpSame,
			URN:  provURN,
			Type: "pulumi:providers:aws",
		}),
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"tags": map[string]any{"a": "1"}}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"tags": map[string]any{"a": "2", "b": "3"}}},
		}),
		// Replace consolidation: OpCreateReplacement then OpReplace then OpDeleteReplaced.
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpCreateReplacement,
			URN:  dupURN1,
			Type: "aws:s3/bucket:Bucket",
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "new-b"}},
		}),
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  dupURN1,
			Type: "aws:s3/bucket:Bucket",
			Keys: []string{"bucket"},
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "old-b"}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "new-b"}},
		}),
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpDeleteReplaced,
			URN:  dupURN1,
			Type: "aws:s3/bucket:Bucket",
		}),
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpCreate,
			URN:  dupURN2,
			Type: "aws:sqs/queue:Queue",
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"name": "q1"}},
		}),
	}

	pd := FromEvents(OpPreview, evts)
	assert.Len(t, pd.Resources(), 3)
	assert.Len(t, pd.ProviderResources(), 1)
	assert.Len(t, pd.AllResources(), 5)
	assert.Empty(t, pd.RefreshResources())

	bucket, err := pd.Resource("myBucket")
	require.NoError(t, err)
	assert.Equal(t, apitype.OpUpdate, bucket.Op)

	cAdd, ok := bucket.LookupProperty("tags.b")
	require.True(t, ok)
	assert.Equal(t, ChangeAdd, cAdd.Kind)
	assert.Equal(t, "3", cAdd.New.StringValue())

	// Replaced resource retained OpReplace + ReplaceKeys.
	replaced, ok := pd.ResourceByURN(dupURN1)
	require.True(t, ok)
	assert.Equal(t, apitype.OpReplace, replaced.Op)
	assert.Equal(t, []string{"bucket"}, replaced.ReplaceKeys)

	// Ambiguous name lookup reports clear error; ResourceByTypeAndName resolves it.
	_, err = pd.Resource("dup")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "multiple user resources named \"dup\"")

	q, ok := pd.ResourceByTypeAndName("aws:sqs/queue:Queue", "dup")
	require.True(t, ok)
	assert.Equal(t, apitype.OpCreate, q.Op)

	// Lookup inside wholly added object.
	pdCreate := FromEvents(OpPreview, []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpCreate,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"tags": map[string]any{"env": "prod"}}},
		}),
	})
	bCreate, err := pdCreate.Resource("myBucket")
	require.NoError(t, err)
	tagEnv, ok := bCreate.LookupProperty("tags.env")
	require.True(t, ok)
	assert.Equal(t, ChangeAdd, tagEnv.Kind)
	assert.Equal(t, "prod", tagEnv.New.StringValue())
}

func makeResOutputsEvent(md apitype.StepEventMetadata) events.EngineEvent {
	return events.EngineEvent{
		EngineEvent: apitype.EngineEvent{
			ResOutputsEvent: &apitype.ResOutputsEvent{
				Metadata: md,
			},
		},
	}
}

func TestFromEvents_RefreshOutputsAndNoDrift(t *testing.T) {
	t.Parallel()

	stackURN := makeURN("pulumi:pulumi:Stack", "proj-dev")
	bucketURN := makeURN("aws:s3/bucket:Bucket", "myBucket")

	t.Run("no-drift refresh resolves OpRefresh to OpSame from ResOutputsEvent", func(t *testing.T) {
		pd := FromEvents(OpRefresh, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  stackURN,
				Type: "pulumi:pulumi:Stack",
			}),
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
		})

		require.Len(t, pd.Resources(), 1)
		r, err := pd.Resource("myBucket")
		require.NoError(t, err)
		assert.Equal(t, apitype.OpSame, r.Op)
		assert.False(t, r.HasChanges())
		assert.False(t, r.HasPropertyDiffs())
		assert.Equal(t, "refresh: no changes", pd.String())
	})

	t.Run("drifted refresh captures refreshed outputs from ResOutputsEvent", func(t *testing.T) {
		pd := FromEvents(OpRefresh, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpUpdate,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "public-read"}},
			}),
		})

		r, err := pd.Resource("myBucket")
		require.NoError(t, err)
		assert.Equal(t, apitype.OpUpdate, r.Op)
		c, ok := r.LookupProperty("acl")
		require.True(t, ok)
		assert.Equal(t, "private", c.Old.StringValue())
		assert.Equal(t, "public-read", c.New.StringValue())
	})

	t.Run("preview --refresh keeps refresh and preview results separate", func(t *testing.T) {
		pd := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpUpdate,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"acl": "authenticated-read"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpUpdate,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "authenticated-read"}},
			}),
		})

		require.Len(t, pd.RefreshResources(), 1)
		assert.Equal(t, apitype.OpSame, pd.RefreshResources()[0].Op)

		r, err := pd.Resource("myBucket")
		require.NoError(t, err)
		assert.Equal(t, apitype.OpUpdate, r.Op)
		c, ok := r.LookupProperty("acl")
		require.True(t, ok)
		assert.Equal(t, "authenticated-read", c.New.StringValue())
	})

	t.Run("combined preview --refresh keeping OpRefresh on outputs classifies same/update/delete", func(t *testing.T) {
		noDrift := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
		})
		require.Len(t, noDrift.RefreshResources(), 1)
		assert.Equal(t, apitype.OpSame, noDrift.RefreshResources()[0].Op)
		assert.False(t, noDrift.RefreshResources()[0].HasChanges())

		drifted := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "public-read"}},
			}),
		})
		require.Len(t, drifted.RefreshResources(), 1)
		assert.Equal(t, apitype.OpUpdate, drifted.RefreshResources()[0].Op)
		assert.True(t, drifted.RefreshResources()[0].HasChanges())

		deleted := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  nil,
			}),
		})
		require.Len(t, deleted.RefreshResources(), 1)
		assert.Equal(t, apitype.OpDelete, deleted.RefreshResources()[0].Op)
		assert.True(t, deleted.RefreshResources()[0].HasChanges())
	})
}

func TestFromEvents_StackOutputsImportAndRead(t *testing.T) {
	t.Parallel()

	stackURN := makeURN("pulumi:pulumi:Stack", "proj-dev")
	bucketURN := makeURN("aws:s3/bucket:Bucket", "myBucket")
	readURN := makeURN("aws:s3/bucket:Bucket", "existing")

	t.Run("stack output change on ResOutputsEvent is captured", func(t *testing.T) {
		pd := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  stackURN,
				Type: "pulumi:pulumi:Stack",
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  stackURN,
				Type: "pulumi:pulumi:Stack",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"endpoint": "old"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"endpoint": "new"}},
			}),
		})

		s, ok := pd.ResourceByURN(stackURN)
		require.True(t, ok)
		assert.True(t, s.HasPropertyDiffs())
		c, found := s.LookupProperty("endpoint")
		require.True(t, found)
		assert.Equal(t, ChangeUpdate, c.Kind)
		assert.Equal(t, "old", c.Old.StringValue())
		assert.Equal(t, "new", c.New.StringValue())
		assert.Contains(t, pd.String(), "endpoint")
	})

	t.Run("OpImport uses ResOutputsEvent baseline after Read", func(t *testing.T) {
		pd := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpImport,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "b1"}},
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpImport,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "b1"}},
				New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "b1"}},
			}),
		})

		r, err := pd.Resource("myBucket")
		require.NoError(t, err)
		assert.Equal(t, apitype.OpImport, r.Op)
		assert.Empty(t, r.PropertyDiffs())
	})

	t.Run("OpRead distinguishes unchanged read from changed read", func(t *testing.T) {
		unchanged := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRead,
				URN:  readURN,
				Type: "aws:s3/bucket:Bucket",
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRead,
				URN:  readURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"arn": "arn:aws:s3:::b"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"arn": "arn:aws:s3:::b"}},
			}),
		})
		rUnchanged, err := unchanged.Resource("existing")
		require.NoError(t, err)
		assert.False(t, rUnchanged.HasChanges())

		changed := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRead,
				URN:  readURN,
				Type: "aws:s3/bucket:Bucket",
			}),
			makeResOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRead,
				URN:  readURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"arn": "arn:aws:s3:::old"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"arn": "arn:aws:s3:::new"}},
			}),
		})
		rChanged, err := changed.Resource("existing")
		require.NoError(t, err)
		assert.True(t, rChanged.HasChanges())
	})
}

func TestFromEvents_ForcedLogicalReplaceDoesNotBackfillPhysicalDeletes(t *testing.T) {
	t.Parallel()

	bucketURN := makeURN("aws:s3/bucket:Bucket", "myBucket")
	pd := FromEvents(OpPreview, []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "same-name", "acl": "private"}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "same-name", "acl": "private"}},
		}),
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpCreateReplacement,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "same-name", "acl": "private"}},
		}),
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpDeleteReplaced,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "same-name", "acl": "private"}},
		}),
	})

	r, err := pd.Resource("myBucket")
	require.NoError(t, err)
	assert.Equal(t, apitype.OpReplace, r.Op)
	assert.Empty(t, r.PropertyDiffs(), "forced replacement with unchanged inputs must not inherit OpDeleteReplaced deletions")
}

func TestFromEvents_EventErrors(t *testing.T) {
	t.Parallel()

	pd := FromEvents(OpPreview, []events.EngineEvent{
		{Error: errors.New("decode failed")},
	})
	require.Error(t, pd.Err())
	assert.Contains(t, pd.Err().Error(), "decode failed")
	assert.NotEqual(t, "preview: no changes", pd.String())
	assert.Contains(t, pd.String(), "decode failed")
}

func TestResourceDiff_SiblingReplaceKinds(t *testing.T) {
	t.Parallel()

	bucketURN := makeURN("aws:s3/bucket:Bucket", "myBucket")
	pd := FromEvents(OpPreview, []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			Keys: []string{"settings"},
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"settings": map[string]any{"id": "1", "label": "old"},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"settings": map[string]any{"id": "2", "label": "new"},
				},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"settings.id":    {Kind: apitype.DiffUpdateReplace, InputDiff: true},
				"settings.label": {Kind: apitype.DiffUpdate, InputDiff: true},
			},
		}),
	})

	r, err := pd.Resource("myBucket")
	require.NoError(t, err)

	idChange, ok := r.LookupProperty("settings.id")
	require.True(t, ok)
	assert.True(t, idChange.Replaces)

	labelChange, ok := r.LookupProperty("settings.label")
	require.True(t, ok)
	assert.False(t, labelChange.Replaces, "non-replacing sibling property must not be marked Replaces via top-level md.Keys")

	// Canonicalizes quoted DetailedDiff keys like tags["env"] to match translated tags.env.
	pdQuoted := FromEvents(OpPreview, []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"tags": map[string]any{"env": "a"}}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"tags": map[string]any{"env": "b"}}},
			DetailedDiff: map[string]apitype.PropertyDiff{
				`tags["env"]`: {Kind: apitype.DiffUpdateReplace, InputDiff: true},
			},
		}),
	})
	rq, err := pdQuoted.Resource("myBucket")
	require.NoError(t, err)
	tagEnv, ok := rq.LookupProperty("tags.env")
	require.True(t, ok)
	assert.True(t, tagEnv.Replaces)
}
