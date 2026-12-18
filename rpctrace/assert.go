package rpctrace

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"strconv"

	"github.com/pulumi/providertest/replay"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
	"github.com/stretchr/testify/require"
)

// ValueAssertion asserts a Pulumi property path inside a recorded request or response.
type ValueAssertion struct {
	call *Call
	doc  json.RawMessage
	path string
}

// Request selects a Pulumi property path in the recorded request.
func (c *Call) Request(path string) *ValueAssertion {
	c.t.t.Helper()
	return &ValueAssertion{call: c, doc: c.entry.Request, path: path}
}

// Response selects a Pulumi property path in the recorded response.
func (c *Call) Response(path string) *ValueAssertion {
	c.t.t.Helper()
	return &ValueAssertion{call: c, doc: c.entry.Response, path: path}
}

// News selects a Pulumi property path under request.news. It validates the recorded
// fixture input, not live provider output.
func (c *Call) News(path string) *ValueAssertion {
	c.t.t.Helper()
	return c.Request(joinPath("news", path))
}

// Olds selects a Pulumi property path under request.olds. It validates the recorded
// fixture input, not live provider output.
func (c *Call) Olds(path string) *ValueAssertion {
	c.t.t.Helper()
	return c.Request(joinPath("olds", path))
}

// OldInputs selects a Pulumi property path under request.oldInputs. It validates the
// recorded fixture input, not live provider output.
func (c *Call) OldInputs(path string) *ValueAssertion {
	c.t.t.Helper()
	return c.Request(joinPath("oldInputs", path))
}

// ResponseInput selects a Pulumi property path under response.inputs.
func (c *Call) ResponseInput(path string) *ValueAssertion {
	c.t.t.Helper()
	return c.Response(joinPath("inputs", path))
}

// DetailedDiffKind selects response.detailedDiff[path].kind.
func (c *Call) DetailedDiffKind(path string) *ValueAssertion {
	c.t.t.Helper()

	value, ok := jsonPath(c.t.t, c.entry.Response, "detailedDiff["+quotePathKey(path)+"].kind")
	require.True(c.t.t, ok, "detailedDiff path %q is missing", path)
	bytes, err := json.Marshal(value)
	require.NoError(c.t.t, err)
	return &ValueAssertion{call: c, doc: bytes, path: ""}
}

// DetailedDiffAbsent asserts response.detailedDiff[path] is absent.
func (c *Call) DetailedDiffAbsent(path string) {
	c.t.t.Helper()

	value, ok := jsonPath(c.t.t, c.entry.Response, "detailedDiff["+quotePathKey(path)+"]")
	require.False(c.t.t, ok, "expected detailedDiff path %q to be absent, got %#v", path, value)
}

// HasNoChanges asserts the Diff response has no changes.
func (c *Call) HasNoChanges() {
	c.t.t.Helper()
	c.Response("changes").Equals("DIFF_NONE")
	c.Response("detailedDiff").Absent()
	c.Response("diffs").Absent()
}

// HasUpdate asserts the Diff response has some changes.
func (c *Call) HasUpdate() {
	c.t.t.Helper()
	c.Response("changes").Equals("DIFF_SOME")
}

// HasReplacement asserts the Diff response replaces path.
func (c *Call) HasReplacement(path string) {
	c.t.t.Helper()
	c.HasUpdate()
	c.Response("replaces").ContainsElement(path)
}

// Equals asserts the selected JSON value equals expected.
func (a *ValueAssertion) Equals(expected any) {
	a.call.t.t.Helper()

	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	if numbersEqual(actual, expected) {
		return
	}
	require.Equal(a.call.t.t, expected, actual, "property path %q", a.path)
}

// JSONEquals asserts the selected JSON string is semantically equal to expected.
func (a *ValueAssertion) JSONEquals(expected string) {
	a.call.t.t.Helper()

	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	actualString, ok := actual.(string)
	require.True(a.call.t.t, ok, "property path %q is not a string", a.path)
	require.JSONEq(a.call.t.t, expected, actualString, "property path %q", a.path)
}

// Contains asserts the selected JSON string contains expected.
func (a *ValueAssertion) Contains(expected string) {
	a.call.t.t.Helper()

	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	actualString, ok := actual.(string)
	require.True(a.call.t.t, ok, "property path %q is not a string", a.path)
	require.Contains(a.call.t.t, actualString, expected, "property path %q", a.path)
}

// ContainsElement asserts the selected JSON array contains expected.
func (a *ValueAssertion) ContainsElement(expected any) {
	a.call.t.t.Helper()

	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	array, ok := actual.([]any)
	require.True(a.call.t.t, ok, "property path %q is not an array", a.path)
	require.Contains(a.call.t.t, array, expected, "property path %q", a.path)
}

// MatchesRegexp asserts the selected JSON string matches expr.
func (a *ValueAssertion) MatchesRegexp(expr string) {
	a.call.t.t.Helper()

	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	actualString, ok := actual.(string)
	require.True(a.call.t.t, ok, "property path %q is not a string", a.path)
	compiled, err := regexp.Compile(expr)
	require.NoError(a.call.t.t, err, "compile regexp %q", expr)
	require.Regexp(a.call.t.t, compiled, actualString, "property path %q", a.path)
}

// Len asserts the selected JSON array has expected length.
func (a *ValueAssertion) Len(expected int) {
	a.call.t.t.Helper()

	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	array, ok := actual.([]any)
	require.True(a.call.t.t, ok, "property path %q is not an array", a.path)
	require.Len(a.call.t.t, array, expected, "property path %q", a.path)
}

// Absent asserts the selected property path is absent.
func (a *ValueAssertion) Absent() {
	a.call.t.t.Helper()

	value, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.False(a.call.t.t, ok, "expected property path %q to be absent, got %#v", a.path, value)
}

// MatchesPattern asserts the selected JSON value matches a replay JSON pattern.
func (a *ValueAssertion) MatchesPattern(pattern json.RawMessage) {
	a.call.t.t.Helper()

	actual, ok := jsonPath(a.call.t.t, a.doc, a.path)
	require.True(a.call.t.t, ok, "property path %q is missing", a.path)
	actualBytes, err := json.Marshal(actual)
	require.NoError(a.call.t.t, err)
	replay.AssertJSONMatchesPattern(a.call.t.t, pattern, actualBytes)
}

func joinPath(prefix, path string) string {
	if path == "" {
		return prefix
	}
	return prefix + "." + path
}

func jsonPath(t require.TestingT, doc json.RawMessage, path string) (any, bool) {
	if len(doc) == 0 {
		return nil, false
	}
	var root any
	decoder := json.NewDecoder(bytes.NewReader(doc))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&root))
	if path == "" {
		return root, true
	}
	parsedPath, err := parsePath(path)
	require.NoError(t, err)

	current := root
	ok := true
	parsedPath.Segments(func(segment property.PathSegment) bool {
		switch segment := segment.(type) {
		case property.IndexSegment:
			array, isArray := current.([]any)
			if !isArray || segment.Index() >= len(array) {
				ok = false
				return false
			}
			current = array[segment.Index()]
		case property.KeySegment:
			object, isObject := current.(map[string]any)
			if !isObject {
				ok = false
				return false
			}
			next, exists := object[segment.Key()]
			if !exists {
				ok = false
				return false
			}
			current = next
		}
		return true
	})
	if !ok {
		return nil, false
	}
	return current, true
}

func numbersEqual(actual, expected any) bool {
	actualNumber, actualOK := numberAsRat(actual)
	expectedNumber, expectedOK := numberAsRat(expected)
	return actualOK && expectedOK && actualNumber.Cmp(expectedNumber) == 0
}

func numberAsRat(value any) (*big.Rat, bool) {
	switch v := value.(type) {
	case json.Number:
		return parseRat(v.String())
	case int:
		return big.NewRat(int64(v), 1), true
	case int8:
		return big.NewRat(int64(v), 1), true
	case int16:
		return big.NewRat(int64(v), 1), true
	case int32:
		return big.NewRat(int64(v), 1), true
	case int64:
		return big.NewRat(v, 1), true
	case uint:
		return ratFromUint64(uint64(v)), true
	case uint8:
		return ratFromUint64(uint64(v)), true
	case uint16:
		return ratFromUint64(uint64(v)), true
	case uint32:
		return ratFromUint64(uint64(v)), true
	case uint64:
		return ratFromUint64(v), true
	case float32:
		return parseRat(strconv.FormatFloat(float64(v), 'g', -1, 32))
	case float64:
		return parseRat(strconv.FormatFloat(v, 'g', -1, 64))
	default:
		return nil, false
	}
}

func ratFromUint64(value uint64) *big.Rat {
	return new(big.Rat).SetInt(new(big.Int).SetUint64(value))
}

func parseRat(value string) (*big.Rat, bool) {
	rat, ok := new(big.Rat).SetString(value)
	return rat, ok
}

func parsePath(path string) (property.Path, error) {
	if path == "" || path[0] == '.' {
		return property.Path{}, errors.New("path must start with a field name or bracket accessor")
	}
	var parsed property.Path
	return parsed, parsed.UnmarshalText([]byte(path))
}

func quotePathKey(key string) string {
	return strconv.Quote(key)
}
