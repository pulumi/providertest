package rpctrace

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJSONPathSyntax(t *testing.T) {
	t.Parallel()

	doc := json.RawMessage(`{
		"news": {
			"region": "us-west-2",
			"parameters": [{"value": "1"}]
		},
		"detailedDiff": {
			"ingress[0].description": {"kind": "UPDATE"},
			"key.with.dot": {"kind": "DELETE"},
			"quoted\"key": {"kind": "DELETE"},
			"slash\\key": {"kind": "ADD"}
		}
	}`)

	tests := []struct {
		name string
		path string
		want any
	}{
		{name: "dot fields", path: "news.region", want: "us-west-2"},
		{name: "array indexes", path: "news.parameters[0].value", want: "1"},
		{name: "bracket key with path syntax", path: `detailedDiff["ingress[0].description"].kind`, want: "UPDATE"},
		{name: "bracket key with dot", path: `detailedDiff["key.with.dot"].kind`, want: "DELETE"},
		{name: "bracket key with quote", path: `detailedDiff["quoted\"key"].kind`, want: "DELETE"},
		{name: "bracket key with backslash", path: `detailedDiff["slash\\key"].kind`, want: "ADD"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := jsonPath(t, doc, tt.path)
			require.True(t, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestJSONPathMissingValues(t *testing.T) {
	t.Parallel()

	doc := json.RawMessage(`{"items": [{"name": "one"}]}`)
	for _, path := range []string{
		"missing",
		"items[1]",
		"items[0].missing",
		"items.name",
		"items[0].name[0]",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			_, ok := jsonPath(t, doc, path)
			require.False(t, ok)
		})
	}
}

func TestParsePathRejectsMalformedPaths(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		".leading",
		"trailing.",
		"double..dot",
		"items[]",
		"items[-1]",
		"items[nope]",
		`items["unterminated]`,
		`items["key"`,
		`items["key"foo]`,
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			_, err := parsePath(path)
			require.Error(t, err)
		})
	}
}
