package rpctrace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pulumi/providertest/grpclog"
	"github.com/pulumi/providertest/providers"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
	"github.com/stretchr/testify/require"
)

const testURN = "urn:pulumi:test::proj::pkg:index:Thing::res"

func TestParseSupportsNDJSONAndJSONArray(t *testing.T) {
	t.Parallel()

	ndjson := []byte(`{"method":"/pulumirpc.ResourceProvider/Configure","request":{"args":{"region":"us-west-2"}},"response":{}}
{"method":"/pulumirpc.ResourceProvider/Check","request":{"urn":"` + testURN + `","news":{}},"errors":["boom"]}`)
	trace := Parse(t, ndjson)
	require.Len(t, trace.Entries(), 2)
	require.Equal(t, []string{"boom"}, trace.Entries()[1].Errors)

	path := filepath.Join(t.TempDir(), "trace.json")
	require.NoError(t, os.WriteFile(path, ndjson, 0600))
	trace = Load(t, path)
	require.Len(t, trace.Entries(), 2)

	array := []byte(`[{"method":"/pulumirpc.ResourceProvider/Check","request":{"urn":"` + testURN + `","news":{}},"errors":["boom"]}]`)
	trace = Parse(t, array)
	require.Len(t, trace.Entries(), 1)
	require.Equal(t, []string{"boom"}, trace.Entries()[0].Errors)
}

func TestFromGrpcLogPreservesErrors(t *testing.T) {
	t.Parallel()

	trace := FromGrpcLog(t, &grpclog.GrpcLog{
		Entries: []grpclog.GrpcLogEntry{{
			Method: string(grpclog.Check),
			Request: []byte(`{
				"urn": "` + testURN + `",
				"news": {}
			}`),
			Errors: []string{"boom"},
		}},
	})
	require.Equal(t, []string{"boom"}, trace.Entries()[0].Errors)
}

func TestTraceSelectionAssertionsAndReplay(t *testing.T) {
	t.Parallel()

	trace := Parse(t, []byte(`[
		{
			"method": "/pulumirpc.ResourceProvider/Configure",
			"request": {"args": {
				"region": "us-west-2",
				"policy": "{\"Statement\":[]}",
				"number": 1
			}},
			"response": {}
		},
		{
			"method": "/pulumirpc.ResourceProvider/Check",
			"request": {
				"urn": "`+testURN+`",
				"news": {
					"region": "us-west-1",
					"parameters": [{"value": "1"}]
				}
			},
			"response": {
				"inputs": {
					"region": "us-west-1",
					"parameters": [{"value": "1"}]
				}
			}
		},
		{
			"method": "/pulumirpc.ResourceProvider/Diff",
			"request": {
				"urn": "`+testURN+`",
				"oldInputs": {"region": "us-east-1"},
				"news": {
					"region": "us-west-1",
					"ingress": [{}]
				},
				"olds": {
					"ingress": [{"description": ""}]
				}
			},
			"response": {
				"changes": "DIFF_SOME",
				"replaces": ["__meta"],
				"detailedDiff": {
					"ingress[0].description": {"kind": "UPDATE"},
					"key.with.dot": {"kind": "DELETE"},
					"quoted\"key": {"kind": "DELETE"},
					"__meta": {"kind": "UPDATE_REPLACE"}
				}
			}
		},
		{
			"method": "/pulumirpc.ResourceProvider/DiffConfig",
			"request": {
				"urn": "urn:pulumi:test::proj::pulumi:providers:pkg::default",
				"oldInputs": {"region": "us-east-1"},
				"news": {"region": "us-west-2"}
			},
			"response": {"changes": "DIFF_NONE"}
		},
		{
			"method": "/pulumirpc.ResourceProvider/Check",
			"request": {
				"urn": "urn:pulumi:test::proj::pkg:index:Thing::error",
				"news": {}
			},
			"errors": ["boom"]
		}
	]`))

	configure := trace.Configure()
	configure.Request("args.region").Equals("us-west-2")
	configure.Request("args.region").Contains("west")
	configure.Request("args.region").MatchesRegexp(`^us-west-\d$`)
	configure.Request("args.policy").JSONEquals(`{"Statement":[]}`)
	configure.Request("args.number").Equals(1)
	configure.Request("args").MatchesPattern([]byte(`{"region":"us-west-2","policy":"*","number":1}`))

	resource := trace.ForURN(testURN)
	check := resource.Check()
	check.News("parameters[0].value").Equals("1")
	check.News("parameters").Len(1)
	check.ResponseInput("region").Equals("us-west-1")

	diff := resource.Diff()
	diff.OldInputs("region").Equals("us-east-1")
	diff.News("region").Equals("us-west-1")
	diff.DetailedDiffKind("ingress[0].description").Equals("UPDATE")
	diff.Response(`detailedDiff["key.with.dot"].kind`).Equals("DELETE")
	diff.Response(`detailedDiff["quoted\"key"].kind`).Equals("DELETE")
	diff.DetailedDiffKind("__meta").Equals("UPDATE_REPLACE")
	diff.DetailedDiffAbsent("missing")
	diff.HasReplacement("__meta")

	trace.DiffConfig().HasNoChanges()
	trace.ForURN("urn:pulumi:test::proj::pkg:index:Thing::error").Check().Response("inputs").Absent()
	require.Equal(t, 1, resource.Checks().Len())
	require.Len(t, resource.Checks().All(), 1)
	require.Equal(t, testURN, trace.ForResource("pkg:index:Thing", "res").Checks().One().Request("urn").value())
	require.Equal(t, "us-west-1", trace.ForResourceWhere(func(urn string) bool {
		return urn == testURN
	}).Checks().Last().ResponseInput("region").value())

	var configureCalls, checkCalls, diffCalls, diffConfigCalls int
	provider, err := providers.NewProviderMock(providers.ProviderMocks{
		Configure: func(_ context.Context, in *pulumirpc.ConfigureRequest) (*pulumirpc.ConfigureResponse, error) {
			configureCalls++
			return &pulumirpc.ConfigureResponse{}, nil
		},
		Check: func(_ context.Context, in *pulumirpc.CheckRequest) (*pulumirpc.CheckResponse, error) {
			checkCalls++
			if in.GetUrn() == "urn:pulumi:test::proj::pkg:index:Thing::error" {
				return nil, fmt.Errorf("boom")
			}
			return &pulumirpc.CheckResponse{Inputs: in.GetNews()}, nil
		},
		Diff: func(_ context.Context, in *pulumirpc.DiffRequest) (*pulumirpc.DiffResponse, error) {
			diffCalls++
			return &pulumirpc.DiffResponse{
				Changes:  pulumirpc.DiffResponse_DIFF_SOME,
				Replaces: []string{"__meta"},
				DetailedDiff: map[string]*pulumirpc.PropertyDiff{
					"ingress[0].description": {Kind: pulumirpc.PropertyDiff_UPDATE},
					"key.with.dot":           {Kind: pulumirpc.PropertyDiff_DELETE},
					"quoted\"key":            {Kind: pulumirpc.PropertyDiff_DELETE},
					"__meta":                 {Kind: pulumirpc.PropertyDiff_UPDATE_REPLACE},
				},
			}, nil
		},
		DiffConfig: func(_ context.Context, in *pulumirpc.DiffRequest) (*pulumirpc.DiffResponse, error) {
			diffConfigCalls++
			return &pulumirpc.DiffResponse{Changes: pulumirpc.DiffResponse_DIFF_NONE}, nil
		},
	})
	require.NoError(t, err)

	trace.Replay(provider)
	require.Equal(t, 1, configureCalls)
	require.Equal(t, 2, checkCalls)
	require.Equal(t, 1, diffCalls)
	require.Equal(t, 1, diffConfigCalls)
}

func TestOnlyMethodsReturnsIndependentTrace(t *testing.T) {
	t.Parallel()

	trace := Parse(t, []byte(`[
		{"method":"/pulumirpc.ResourceProvider/Configure","request":{"args":{"region":"us-west-2"}},"response":{}},
		{"method":"/pulumirpc.ResourceProvider/Check","request":{"urn":"`+testURN+`","news":{}},"response":{"inputs":{}},"errors":["boom"]}
	]`))

	checks := trace.OnlyMethods(grpclog.Check)
	require.Len(t, checks.Entries(), 1)
	require.Len(t, trace.Entries(), 2)

	entries := checks.Entries()
	entries[0].Request[0] = '['
	entries[0].Errors[0] = "changed"
	require.Equal(t, "boom", checks.Entries()[0].Errors[0])
	require.Equal(t, byte('{'), checks.Entries()[0].Request[0])
}

func TestReplayAllowsOnlyDefaultNonMutatingMethods(t *testing.T) {
	t.Parallel()

	require.NoError(t, validateReplayable([]Entry{{Method: string(grpclog.Check)}}, replayOptions{}))
	require.True(t, isReplayAllowed(string(grpclog.Check), replayOptions{}))
	require.True(t, isReplayAllowed(string(grpclog.Diff), replayOptions{}))
	require.True(t, isReplayAllowed(string(grpclog.Configure), replayOptions{}))
	require.True(t, isReplayAllowed(string(grpclog.CheckConfig), replayOptions{}))
	require.True(t, isReplayAllowed(string(grpclog.DiffConfig), replayOptions{}))
	require.ErrorContains(t, validateReplayable(nil, replayOptions{}), "no entries selected")
	for _, method := range []grpclog.Method{
		grpclog.Read,
		grpclog.Invoke,
		grpclog.Create,
		grpclog.Update,
		grpclog.Delete,
		grpclog.Call,
		grpclog.Construct,
		grpclog.Attach,
		grpclog.GetSchema,
		grpclog.GetMapping,
		grpclog.GetMappings,
		grpclog.Cancel,
	} {
		require.False(t, isReplayAllowed(string(method), replayOptions{}), method)
		require.ErrorContains(t, validateReplayable([]Entry{
			{Method: string(grpclog.Check)},
			{Method: string(method)},
		}, replayOptions{}), "not allowed by default", method)
	}
	require.NoError(t, validateReplayable([]Entry{{Method: string(grpclog.Read)}}, replayOptions{allowRead: true}))
	require.NoError(t, validateReplayable([]Entry{{Method: string(grpclog.Invoke)}}, replayOptions{allowInvoke: true}))
	for _, method := range []grpclog.Method{grpclog.Create, grpclog.Update, grpclog.Delete} {
		require.NoError(t, validateReplayable([]Entry{{Method: string(method)}}, replayOptions{allowSideEffects: true}))
	}
}

func (a *ValueAssertion) value() any {
	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	return actual
}
