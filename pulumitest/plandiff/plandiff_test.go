package plandiff

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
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
		"secretPlain": map[string]any{
			sig.Key:     sig.Secret,
			"plaintext": "s3cr3t",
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
	assert.True(t, MatchesValue(m["secretPlain"], SecretValue("s3cr3t")))
	assert.True(t, MatchesValue(m["secretBare"], Secret()))
	assert.True(t, MatchesValue(m["num"], 42))
	assert.True(t, MatchesValue(m["unknownStr"], Any()))

	assert.Equal(t, "[secret]", FormatValue(m["secretPlain"]))
	assert.Equal(t, "[computed]", FormatValue(m["unknownStr"]))
	assert.False(t, strings.Contains(FormatValue(m["secretPlain"]), "s3cr3t"))
}

func TestFromEvents_RefreshAndReplaceAndLookup(t *testing.T) {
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
		// Simulate preview --refresh: refresh event followed by update event for same URN.
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpRefresh,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "public-read"}},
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
	assert.Len(t, pd.RefreshResources(), 1)

	bucket, err := pd.Resource("myBucket")
	require.NoError(t, err)
	assert.Equal(t, apitype.OpUpdate, bucket.Op)

	cAdd, ok := bucket.LookupProperty("tags.b")
	require.True(t, ok)
	assert.Equal(t, ChangeAdd, cAdd.Kind)
	assert.Equal(t, "3", cAdd.New.StringValue())

	// Refresh step was preserved separately.
	assert.Equal(t, apitype.OpRefresh, pd.RefreshResources()[0].Op)
	refreshAcl, ok := pd.RefreshResources()[0].LookupProperty("acl")
	require.True(t, ok)
	assert.Equal(t, "private", refreshAcl.Old.StringValue())
	assert.Equal(t, "public-read", refreshAcl.New.StringValue())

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
