package rpctrace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pulumi/providertest/grpclog"
	"github.com/pulumi/providertest/providers"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
	"github.com/stretchr/testify/require"
)

func TestWriteFileWritesSanitizedNDJSONAndRefusesOverwrite(t *testing.T) {
	t.Parallel()

	trace := Parse(t, []byte(`[
		{
			"method": "/pulumirpc.ResourceProvider/Configure",
			"request": {"args": {"plain": "ok", "secret": {"4dabf18193072939515e22adb298388d": "1b47061264138c4ac30d75fd1eb44270", "value": "secret-value"}}},
			"response": {}
		},
		{
			"method": "/pulumirpc.ResourceProvider/Check",
			"request": {"urn": "`+testURN+`", "news": {}},
			"errors": ["boom"]
		}
	]`))

	path := filepath.Join(t.TempDir(), "nested", "grpc.json")
	trace.WriteFile(path, WriteOptions{})

	bytes, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(bytes), "secret-value")
	require.Contains(t, string(bytes), "REDACTED BY PROVIDERTEST")
	require.NotContains(t, string(bytes), "\n\n")

	lines := splitNonEmptyLines(string(bytes))
	require.Len(t, lines, 2)
	var entry Entry
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &entry))
	require.Equal(t, []string{"boom"}, entry.Errors)

	require.ErrorContains(t, validateWriteFile(path, WriteOptions{}), "refusing to overwrite")
	trace.WriteFile(path, WriteOptions{Overwrite: true})
}

func TestWriteFileCanSkipSanitize(t *testing.T) {
	t.Parallel()

	trace := Parse(t, []byte(`{"method":"/pulumirpc.ResourceProvider/Configure","request":{"args":{"secret":{"4dabf18193072939515e22adb298388d":"1b47061264138c4ac30d75fd1eb44270","value":"secret-value"}}},"response":{}}`))

	path := filepath.Join(t.TempDir(), "grpc.json")
	trace.WriteFile(path, WriteOptions{SkipSanitize: true})
	bytes, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(bytes), "secret-value")
}

func TestTransformReplacesAndWildcardsCopies(t *testing.T) {
	t.Parallel()

	trace := Parse(t, []byte(`[
		{
			"method": "/pulumirpc.ResourceProvider/Check",
			"request": {"urn": "`+testURN+`", "news": {"region": "us-east-1", "items": [{"name": "old"}]}},
			"response": {"inputs": {"region": "us-east-1", "items": [{"name": "old"}], "removed": "stale"}}
		}
	]`))

	transformed := trace.Transform(
		ReplaceRequest("news.region", "us-west-2"),
		ReplaceRequest("news.items[0].name", "new"),
		SetRequest("news.created", true),
		ReplaceResponse("inputs.region", "us-west-2"),
		WildcardResponse("inputs.items[0].name"),
		RemoveResponse("inputs.removed"),
	)

	original := trace.ForURN(testURN).Check()
	original.News("region").Equals("us-east-1")
	original.News("items[0].name").Equals("old")

	check := transformed.ForURN(testURN).Check()
	check.News("region").Equals("us-west-2")
	check.News("items[0].name").Equals("new")
	check.News("created").Equals(true)
	check.ResponseInput("region").Equals("us-west-2")
	check.ResponseInput("items[0].name").Equals("*")
	check.ResponseInput("removed").Absent()
}

func TestTransformRejectsMissingPath(t *testing.T) {
	t.Parallel()

	trace := Parse(t, []byte(`{"method":"/pulumirpc.ResourceProvider/Check","request":{"urn":"`+testURN+`","news":{}},"response":{"inputs":{}}}`))

	_, err := ReplaceRequest("news.missing", "value")(trace.Entries()[0])
	require.ErrorContains(t, err, "missing key")

	_, err = SetRequest("missing.value", "value")(trace.Entries()[0])
	require.ErrorContains(t, err, "missing key")

	_, err = RemoveResponse("inputs.missing")(trace.Entries()[0])
	require.ErrorContains(t, err, "missing key")
}

func TestReplayOptionsAllowOptInMethods(t *testing.T) {
	t.Parallel()

	trace := Parse(t, []byte(`[
		{
			"method": "/pulumirpc.ResourceProvider/Read",
			"request": {"urn": "`+testURN+`", "id": "id", "properties": {}},
			"response": {"id": "id", "properties": {}}
		},
		{
			"method": "/pulumirpc.ResourceProvider/Invoke",
			"request": {"tok": "pkg:index:fn", "args": {}},
			"response": {"return": {}}
		},
		{
			"method": "/pulumirpc.ResourceProvider/Create",
			"request": {"urn": "`+testURN+`", "properties": {}},
			"response": {"id": "id", "properties": {}}
		}
	]`))

	var readCalls, invokeCalls, createCalls int
	provider, err := providers.NewProviderMock(providers.ProviderMocks{
		Read: func(_ context.Context, in *pulumirpc.ReadRequest) (*pulumirpc.ReadResponse, error) {
			readCalls++
			return &pulumirpc.ReadResponse{Id: in.GetId(), Properties: in.GetProperties()}, nil
		},
		Invoke: func(_ context.Context, in *pulumirpc.InvokeRequest) (*pulumirpc.InvokeResponse, error) {
			invokeCalls++
			return &pulumirpc.InvokeResponse{Return: in.GetArgs()}, nil
		},
		Create: func(_ context.Context, in *pulumirpc.CreateRequest) (*pulumirpc.CreateResponse, error) {
			createCalls++
			return &pulumirpc.CreateResponse{Id: "id", Properties: in.GetProperties()}, nil
		},
	})
	require.NoError(t, err)

	require.ErrorContains(t, validateReplayable(trace.Entries(), replayOptions{}), "not allowed by default")
	trace.Replay(provider, AllowRead(), AllowInvoke(), AllowSideEffects())
	require.Equal(t, 1, readCalls)
	require.Equal(t, 1, invokeCalls)
	require.Equal(t, 1, createCalls)

	require.True(t, isReplayAllowed(string(grpclog.Read), replayOptions{allowRead: true}))
	require.True(t, isReplayAllowed(string(grpclog.Invoke), replayOptions{allowInvoke: true}))
	require.True(t, isReplayAllowed(string(grpclog.Create), replayOptions{allowSideEffects: true}))
}

func splitNonEmptyLines(s string) []string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
