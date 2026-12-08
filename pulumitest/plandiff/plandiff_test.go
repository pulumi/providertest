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
}
