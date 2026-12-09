package assertdiff

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pulumi/providertest/pulumitest/plandiff"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/sig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type spyT struct {
	errors []string
	fatals []string
}

func (s *spyT) Helper() {}

func (s *spyT) Errorf(format string, args ...any) {
	s.errors = append(s.errors, fmt.Sprintf(format, args...))
}

func (s *spyT) Fatalf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	s.fatals = append(s.fatals, msg)
	panic(spyFatalPanic{msg: msg})
}

type spyFatalPanic struct{ msg string }

func runFatal(fn func()) (msg string, panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			if sp, ok := r.(spyFatalPanic); ok {
				msg = sp.msg
				panicked = true
				return
			}
			panic(r)
		}
	}()
	fn()
	return "", false
}

func preEvent(md apitype.StepEventMetadata) events.EngineEvent {
	return events.EngineEvent{
		EngineEvent: apitype.EngineEvent{
			ResourcePreEvent: &apitype.ResourcePreEvent{Metadata: md},
		},
	}
}

func resOutputsEvent(md apitype.StepEventMetadata) events.EngineEvent {
	return events.EngineEvent{
		EngineEvent: apitype.EngineEvent{
			ResOutputsEvent: &apitype.ResOutputsEvent{Metadata: md},
		},
	}
}

func TestAssertDiff_NoChanges(t *testing.T) {
	t.Parallel()

	t.Run("nil diff fails fast", func(t *testing.T) {
		spy := &spyT{}
		msg, panicked := runFatal(func() {
			HasNoChanges(spy, nil)
		})
		require.True(t, panicked)
		assert.Contains(t, msg, "no diff recorded")
	})

	t.Run("event stream error fails fast", func(t *testing.T) {
		pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
			{Error: errors.New("corrupt event")},
		})
		for _, fn := range []func(TestingT){
			func(tt TestingT) { HasNoChanges(tt, pd) },
			func(tt TestingT) { HasNoDeletes(tt, pd) },
		} {
			spy := &spyT{}
			msg, panicked := runFatal(func() { fn(spy) })
			require.True(t, panicked)
			assert.Contains(t, msg, "event stream")
			assert.Contains(t, msg, "corrupt event")
		}
	})

	t.Run("passes when all steps are OpSame", func(t *testing.T) {
		pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
			preEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
				Type: "aws:s3/bucket:Bucket",
			}),
		})
		HasNoChanges(t, pd)
		HasNoDeletes(t, pd)
		HasNoReplacements(t, pd)
		ResourceUnchanged(t, pd, "b")
		PropertyUnchanged(t, pd, "b", "tagsAll")
	})

	t.Run("no-drift refresh passes HasNoChanges", func(t *testing.T) {
		pd := plandiff.FromEvents(plandiff.OpRefresh, []events.EngineEvent{
			preEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  "urn:pulumi:dev::p::pulumi:pulumi:Stack::p-dev",
				Type: "pulumi:pulumi:Stack",
			}),
			preEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			resOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
		})
		HasNoChanges(t, pd)
		ResourceUnchanged(t, pd, "b")
	})

	t.Run("fails when refresh step has changes", func(t *testing.T) {
		pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
			preEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			resOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpUpdate,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "public-read"}},
			}),
		})
		spy := &spyT{}
		HasNoChanges(spy, pd)
		require.Len(t, spy.errors, 1)
		assert.Contains(t, spy.errors[0], "expected no changes in preview diff")
		assert.Contains(t, spy.errors[0], "acl")
	})

	t.Run("combined preview --refresh with no drift passes HasNoChanges", func(t *testing.T) {
		pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
			preEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
			resOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRefresh,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			}),
		})
		HasNoChanges(t, pd)
	})

	t.Run("stack output change fails HasNoChanges and unchanged OpRead passes", func(t *testing.T) {
		pdChanged := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
			preEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  "urn:pulumi:dev::p::pulumi:pulumi:Stack::p-dev",
				Type: "pulumi:pulumi:Stack",
			}),
			resOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpSame,
				URN:  "urn:pulumi:dev::p::pulumi:pulumi:Stack::p-dev",
				Type: "pulumi:pulumi:Stack",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"url": "old"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"url": "new"}},
			}),
		})
		spy := &spyT{}
		HasNoChanges(spy, pdChanged)
		require.Len(t, spy.errors, 1)
		HasPropertyUpdate(t, pdChanged, "p-dev", "url", "old", "new")

		pdRead := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
			preEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRead,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::existing",
				Type: "aws:s3/bucket:Bucket",
			}),
			resOutputsEvent(apitype.StepEventMetadata{
				Op:   apitype.OpRead,
				URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::existing",
				Type: "aws:s3/bucket:Bucket",
				Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"arn": "a"}},
				New:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"arn": "a"}},
			}),
		})
		HasNoChanges(t, pdRead)
	})
}

func TestAssertDiff_PropertyAndExactAssertions(t *testing.T) {
	t.Parallel()

	pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::myBucket",
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"tags": map[string]any{"env": "dev"},
				},
				Outputs: map[string]any{
					"tags": map[string]any{"env": "dev"},
					"labels": map[string]any{
						"env": "dev",
						"old": "gone",
					},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"tags": map[string]any{"env": "prod"},
					"labels": map[string]any{
						"env":  plugin.UnknownStringValue,
						"team": plugin.UnknownStringValue,
					},
				},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"tags.env":    {Kind: apitype.DiffUpdate, InputDiff: true},
				"labels.env":  {Kind: apitype.DiffUpdate, InputDiff: false},
				"labels.team": {Kind: apitype.DiffAdd, InputDiff: false},
				"labels.old":  {Kind: apitype.DiffDelete, InputDiff: false},
			},
		}),
	})

	ResourceOp(t, pd, "myBucket", apitype.OpUpdate)
	HasNoDeletes(t, pd)
	HasNoReplacements(t, pd)
	PropertyUnchanged(t, pd, "myBucket", "bucket")
	HasPropertyUpdate(t, pd, "myBucket", "tags.env", "dev", "prod")
	HasPropertyUpdate(t, pd, "myBucket", "labels.env", "dev", plandiff.Unknown())
	HasPropertyAdd(t, pd, "myBucket", "labels.team", plandiff.Unknown())
	HasPropertyDelete(t, pd, "myBucket", "labels.old", "gone")

	HasExactPropertyDiffs(t, pd, "myBucket", plandiff.Expect{
		Adds: map[string]any{
			"labels.team": plandiff.Unknown(),
		},
		Deletes: map[string]any{
			"labels.old": "gone",
		},
		Updates: map[string]plandiff.Change{
			"tags.env":   {Old: "dev", New: "prod"},
			"labels.env": {Old: "dev", New: plandiff.Unknown()},
		},
	})

	// Missing an expected property or leaving an unexpected extra diff fails HasExactPropertyDiffs.
	spy := &spyT{}
	HasExactPropertyDiffs(spy, pd, "myBucket", plandiff.Expect{
		Updates: map[string]plandiff.Change{
			"tags.env": {Old: "dev", New: "prod"},
		},
	})
	require.Len(t, spy.errors, 1)
	assert.Contains(t, spy.errors[0], "unexpected add \"labels.team\"")
	assert.Contains(t, spy.errors[0], "unexpected delete \"labels.old\"")
	assert.Contains(t, spy.errors[0], "unexpected update \"labels.env\"")

	// PropertyUnchanged fails when a diff exists.
	spyUnchanged := &spyT{}
	PropertyUnchanged(spyUnchanged, pd, "myBucket", "labels.env")
	require.Len(t, spyUnchanged.errors, 1)
	assert.Contains(t, spyUnchanged.errors[0], "labels.env")

	// HasPropertyUpdate fails on wrong expected value.
	spyWrongVal := &spyT{}
	HasPropertyUpdate(spyWrongVal, pd, "myBucket", "tags.env", "dev", "staging")
	require.Len(t, spyWrongVal.errors, 1)
	assert.Contains(t, spyWrongVal.errors[0], "staging")

	// Duplicate canonical paths in Expect.Adds fail fast.
	spyDup := &spyT{}
	msg, panicked := runFatal(func() {
		HasExactPropertyDiffs(spyDup, pd, "myBucket", plandiff.Expect{
			Adds: map[string]any{
				"labels.team":    "a",
				`labels["team"]`: "b",
			},
		})
	})
	require.True(t, panicked)
	assert.Contains(t, msg, "duplicate path")
}

func TestAssertDiff_CatchesOutputOnlyCollapseBug(t *testing.T) {
	t.Parallel()

	pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::myBucket",
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{"tags": map[string]any{"app": "web"}},
				Outputs: map[string]any{
					"tags":    map[string]any{"app": "web"},
					"tagsAll": map[string]any{"app": "web", "env": "dev"},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{"tags": map[string]any{"app": "web"}},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"tagsAll.env": {Kind: apitype.DiffUpdate, InputDiff: false},
			},
		}),
	})

	// Matches real CLI display: an output-only nested DetailedDiff renders as a full `- tagsAll` deletion.
	spy := &spyT{}
	PropertyUnchanged(spy, pd, "myBucket", "tagsAll")
	require.Len(t, spy.errors, 1)
	assert.Contains(t, spy.errors[0], "delete diff")
}

func TestAssertDiff_ReplaceKeysAndDeletes(t *testing.T) {
	t.Parallel()

	pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::myBucket",
			Type: "aws:s3/bucket:Bucket",
			Keys: []string{"bucket"},
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "a"}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"bucket": "b"}},
		}),
	})

	HasReplaceKeys(t, pd, "myBucket", "bucket")

	spyDel := &spyT{}
	HasNoDeletes(spyDel, pd)
	require.Len(t, spyDel.errors, 1)

	spyRep := &spyT{}
	HasNoReplacements(spyRep, pd)
	require.Len(t, spyRep.errors, 1)

	spyKey := &spyT{}
	HasReplaceKeys(spyKey, pd, "myBucket", "bucket", "region")
	require.Len(t, spyKey.errors, 1)
	assert.True(t, strings.Contains(spyKey.errors[0], "missing [region]"))

	pdQuoted := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::myBucket",
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"tags": map[string]any{"env": "a"}}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"tags": map[string]any{"env": "b"}}},
			DetailedDiff: map[string]apitype.PropertyDiff{
				`tags["env"]`: {Kind: apitype.DiffUpdateReplace, InputDiff: true},
			},
		}),
	})
	HasReplaceKeys(t, pdQuoted, "myBucket", `tags["env"]`)

	pdHyphenKey := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpReplace,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::myBucket",
			Type: "aws:s3/bucket:Bucket",
			Keys: []string{"my-key"},
			Old:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"my-key": "a"}},
			New:  &apitype.StepEventStateMetadata{Inputs: map[string]any{"my-key": "b"}},
		}),
	})
	HasReplaceKeys(t, pdHyphenKey, "myBucket", "my-key")
	HasReplaceKeys(t, pdHyphenKey, "myBucket", `["my-key"]`)

	// Refresh-step OpDelete during preview --refresh must fail HasNoDeletes.
	pdRefreshDelete := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpRefresh,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::vanished",
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
		}),
		resOutputsEvent(apitype.StepEventMetadata{
			Op:   apitype.OpRefresh,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::vanished",
			Type: "aws:s3/bucket:Bucket",
			Old:  &apitype.StepEventStateMetadata{Outputs: map[string]any{"acl": "private"}},
			New:  nil,
		}),
	})
	spyRefreshDel := &spyT{}
	HasNoDeletes(spyRefreshDel, pdRefreshDelete)
	require.Len(t, spyRefreshDel.errors, 1)
	assert.Contains(t, spyRefreshDel.errors[0], "vanished")
}

func TestAssertDiff_SecretRedactionInFailures(t *testing.T) {
	t.Parallel()

	pdBlinded := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"secret": map[string]any{sig.Key: sig.Secret, "ciphertext": "[secret]"},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"secret": map[string]any{sig.Key: sig.Secret, "ciphertext": "[secret]"},
				},
			},
			DetailedDiff: map[string]apitype.PropertyDiff{
				"secret": {Kind: apitype.DiffUpdate, InputDiff: true},
			},
		}),
	})
	HasPropertyUpdate(t, pdBlinded, "b", "secret", plandiff.Secret(), plandiff.Secret())

	pdPlaintext := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"secret": map[string]any{sig.Key: sig.Secret, "plaintext": `"actual-old"`},
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"secret": map[string]any{sig.Key: sig.Secret, "plaintext": `"actual-new"`},
				},
			},
		}),
	})

	spy := &spyT{}
	HasPropertyUpdate(spy, pdPlaintext, "b", "secret", plandiff.Secret(), "not-a-secret")
	require.Len(t, spy.errors, 1)
	assert.NotContains(t, spy.errors[0], "actual-old")
	assert.NotContains(t, spy.errors[0], "actual-new")
	assert.Contains(t, spy.errors[0], "[secret]")
}

func TestAssertDiff_FailurePaths(t *testing.T) {
	t.Parallel()

	pd := plandiff.FromEvents(plandiff.OpPreview, []events.EngineEvent{
		preEvent(apitype.StepEventMetadata{
			Op:   apitype.OpUpdate,
			URN:  "urn:pulumi:dev::p::aws:s3/bucket:Bucket::b",
			Type: "aws:s3/bucket:Bucket",
			Old: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"del": "old-del",
					"upd": "old-upd",
				},
			},
			New: &apitype.StepEventStateMetadata{
				Inputs: map[string]any{
					"add": "new-add",
					"upd": "new-upd",
				},
			},
		}),
	})

	cases := []struct {
		name string
		call func(TestingT)
		want string
	}{
		{
			name: "ResourceOp mismatch",
			call: func(tt TestingT) { ResourceOp(tt, pd, "b", apitype.OpCreate) },
			want: "expected resource \"b\" to have op \"create\"",
		},
		{
			name: "ResourceUnchanged on updated resource",
			call: func(tt TestingT) { ResourceUnchanged(tt, pd, "b") },
			want: "expected resource \"b\" to be unchanged",
		},
		{
			name: "HasPropertyAdd missing",
			call: func(tt TestingT) { HasPropertyAdd(tt, pd, "b", "missing", "x") },
			want: "expected add diff on property \"missing\"",
		},
		{
			name: "HasPropertyAdd wrong kind",
			call: func(tt TestingT) { HasPropertyAdd(tt, pd, "b", "upd", "new-upd") },
			want: "expected add diff on property \"upd\" of resource \"b\", got update",
		},
		{
			name: "HasPropertyAdd wrong value",
			call: func(tt TestingT) { HasPropertyAdd(tt, pd, "b", "add", "wrong") },
			want: "property \"add\" add on resource \"b\": expected \"wrong\"",
		},
		{
			name: "HasPropertyDelete missing",
			call: func(tt TestingT) { HasPropertyDelete(tt, pd, "b", "missing", "x") },
			want: "expected delete diff on property \"missing\"",
		},
		{
			name: "HasPropertyDelete wrong kind",
			call: func(tt TestingT) { HasPropertyDelete(tt, pd, "b", "upd", "old-upd") },
			want: "expected delete diff on property \"upd\" of resource \"b\", got update",
		},
		{
			name: "HasPropertyDelete wrong value",
			call: func(tt TestingT) { HasPropertyDelete(tt, pd, "b", "del", "wrong") },
			want: "property \"del\" delete on resource \"b\": expected old value \"wrong\"",
		},
		{
			name: "HasExactPropertyDiffs missing and value mismatches",
			call: func(tt TestingT) {
				HasExactPropertyDiffs(tt, pd, "b", plandiff.Expect{
					Adds:    map[string]any{"add": "wrong-add", "extra": "1"},
					Deletes: map[string]any{"del": "wrong-del"},
					Updates: map[string]plandiff.Change{
						"upd": {Old: "wrong-old", New: "wrong-new"},
					},
				})
			},
			want: "missing add on \"extra\"",
		},
		{
			name: "HasExactPropertyDiffs wrong kind",
			call: func(tt TestingT) {
				HasExactPropertyDiffs(tt, pd, "b", plandiff.Expect{
					Adds:    map[string]any{"del": "old-del", "add": "new-add"},
					Updates: map[string]plandiff.Change{"upd": {Old: "old-upd", New: "new-upd"}},
				})
			},
			want: "path \"del\": expected add, got delete",
		},
		{
			name: "HasReplaceKeys on non-replaced resource",
			call: func(tt TestingT) { HasReplaceKeys(tt, pd, "b", "upd") },
			want: "expected resource \"b\" to be replaced",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyT{}
			tc.call(spy)
			require.Len(t, spy.errors, 1)
			assert.Contains(t, spy.errors[0], tc.want)
		})
	}
}
