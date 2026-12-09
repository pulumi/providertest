package plandiff

import (
	"errors"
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

func TestResourceDiff_LookupAndSecretRedaction(t *testing.T) {
	t.Parallel()

	urn := makeURN("aws:s3/bucket:Bucket", "b")
	pd := FromEvents(OpPreview, []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  urn,
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"name":   "in-old",
					"secret": map[string]any{sig.Key: sig.Secret, "plaintext": `"top-secret-old"`},
					"rules":  []any{map[string]any{"port": float64(80)}},
					"tags": map[string]any{
						"aws:cloudformation:stack-name": "old-stack",
					},
				},
				Outputs: map[string]any{
					"tags": map[string]any{
						"aws:cloudformation:stack-name": "old-stack",
					},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"name":   "in-new",
					"secret": map[string]any{sig.Key: sig.Secret, "plaintext": `"top-secret-new"`},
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
		}),
	})

	rd, err := pd.Resource("b")
	require.NoError(t, err)
	assert.Equal(t, []resource.PropertyPath{{"hidden"}}, rd.HiddenDiffs)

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

func TestMatchersAndSecretRedaction(t *testing.T) {
	t.Parallel()

	computed := resource.NewComputedProperty(resource.Computed{Element: resource.NewStringProperty("")})
	secretStr := resource.MakeSecret(resource.NewStringProperty("s3cr3t"))
	secretUnknown := resource.MakeSecret(computed)

	assert.True(t, MatchesValue(computed, Unknown()))
	assert.True(t, MatchesValue(computed, Any()))
	assert.True(t, MatchesValue(resource.NewNumberProperty(42), 42))
	assert.True(t, MatchesValue(secretStr, Secret()))
	assert.True(t, MatchesValue(secretUnknown, Secret()))
	assert.Equal(t, "[secret]", FormatValue(secretStr))
	assert.Equal(t, "[computed]", FormatValue(computed))
	assert.False(t, strings.Contains(FormatValue(secretStr), "s3cr3t"))

	// Blinded secrets from real `--event-log` streams (`ciphertext: "[secret]"`) match Secret() and format safely.
	pd := FromEvents(OpPreview, []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpCreate,
			URN:  makeURN("aws:s3/bucket:Bucket", "b"),
			Type: "aws:s3/bucket:Bucket",
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"token": map[string]any{sig.Key: sig.Secret, "ciphertext": "[secret]"},
				},
			},
		}),
	})
	r, err := pd.Resource("b")
	require.NoError(t, err)
	tokenChange, ok := r.LookupProperty("token")
	require.True(t, ok)
	assert.True(t, MatchesValue(tokenChange.New, Secret()))
	assert.Equal(t, "[secret]", FormatValue(tokenChange.New))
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

	// Canonicalizes top-level md.Keys needing quoting (e.g. "my-key" -> `["my-key"]`).
	pdKey := FromEvents(OpPreview, []events.EngineEvent{
		makeResourcePreEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  bucketURN,
			Type: "aws:s3/bucket:Bucket",
			Keys: []string{"my-key"},
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"my-key": "a"}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"my-key": "b"}},
		}),
	})
	rk, err := pdKey.Resource("myBucket")
	require.NoError(t, err)
	assert.Equal(t, []string{`["my-key"]`}, rk.ReplaceKeys)
	myKeyChange, ok := rk.LookupProperty(`["my-key"]`)
	require.True(t, ok)
	assert.True(t, myKeyChange.Replaces)
}

func TestResourceDiff_LookupBeneathAtomicValueUpdate(t *testing.T) {
	t.Parallel()

	bucketURN := makeURN("aws:s3/bucket:Bucket", "myBucket")

	t.Run("object to string reports descendant delete and leaves missing descendant false", func(t *testing.T) {
		pd := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpUpdate,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"config": map[string]any{"enabled": true}}},
				New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"config": "disabled"}},
			}),
		})
		r, err := pd.Resource("myBucket")
		require.NoError(t, err)

		c, ok := r.LookupProperty("config.enabled")
		require.True(t, ok)
		assert.Equal(t, ChangeDelete, c.Kind)
		assert.True(t, c.Old.BoolValue())

		_, missing := r.LookupProperty("config.missing")
		assert.False(t, missing)
	})

	t.Run("string to object reports descendant add", func(t *testing.T) {
		pd := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpUpdate,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"config": "disabled"}},
				New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"config": map[string]any{"enabled": true}}},
			}),
		})
		r, err := pd.Resource("myBucket")
		require.NoError(t, err)

		c, ok := r.LookupProperty("config.enabled")
		require.True(t, ok)
		assert.Equal(t, ChangeAdd, c.Kind)
		assert.True(t, c.New.BoolValue())
	})

	t.Run("object to unknown reports descendant update to computed", func(t *testing.T) {
		pd := FromEvents(OpPreview, []events.EngineEvent{
			makeResourcePreEvent(apitype.StepEventMetadata{
				Op:   apitype.OpUpdate,
				URN:  bucketURN,
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"config": map[string]any{"enabled": true}}},
				New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"config": plugin.UnknownStringValue}},
			}),
		})
		r, err := pd.Resource("myBucket")
		require.NoError(t, err)

		c, ok := r.LookupProperty("config.enabled")
		require.True(t, ok)
		assert.Equal(t, ChangeUpdate, c.Kind)
		assert.True(t, c.Old.BoolValue())
		assert.True(t, IsUnknown(c.New))
	})
}
