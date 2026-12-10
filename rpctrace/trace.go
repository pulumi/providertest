package rpctrace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/pulumi/providertest/grpclog"
	"github.com/pulumi/providertest/replay"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
	"github.com/stretchr/testify/require"
)

// Entry is one Pulumi ResourceProvider gRPC log entry.
type Entry struct {
	Method   string          `json:"method"`
	Request  json.RawMessage `json:"request,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
	Errors   []string        `json:"errors,omitempty"`
	Progress string          `json:"progress,omitempty"`
}

// Trace is a selected provider RPC trace bound to one test.
type Trace struct {
	t       *testing.T
	entries []Entry
}

// Load reads a provider RPC trace from path.
func Load(t *testing.T, path string) *Trace {
	t.Helper()

	bytes, err := os.ReadFile(path)
	require.NoError(t, err)
	return Parse(t, bytes)
}

// Parse parses a provider RPC trace from newline-delimited JSON or a JSON array.
func Parse(t *testing.T, bytes []byte) *Trace {
	t.Helper()

	entries, err := parseEntries(bytes)
	require.NoError(t, err)
	return &Trace{t: t, entries: entries}
}

// FromGrpcLog converts a grpclog.GrpcLog into a Trace.
func FromGrpcLog(t *testing.T, log *grpclog.GrpcLog) *Trace {
	t.Helper()

	require.NotNil(t, log)
	entries := make([]Entry, 0, len(log.Entries))
	for _, entry := range log.Entries {
		if isPartial(entry.Method, entry.Progress) {
			continue
		}
		entries = append(entries, Entry{
			Method:   entry.Method,
			Request:  cloneRawMessage(entry.Request),
			Response: cloneRawMessage(entry.Response),
			Errors:   append([]string(nil), entry.Errors...),
			Progress: entry.Progress,
		})
	}
	return &Trace{t: t, entries: entries}
}

func parseEntries(bytes []byte) ([]Entry, error) {
	var arrayEntries []Entry
	if err := json.Unmarshal(bytes, &arrayEntries); err == nil {
		return filterPartialEntries(arrayEntries), nil
	}

	var entries []Entry
	for lineNumber, line := range strings.Split(string(bytes), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry Entry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, fmt.Errorf("parse line %d: %w", lineNumber+1, err)
		}
		if isPartial(entry.Method, entry.Progress) {
			continue
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func filterPartialEntries(entries []Entry) []Entry {
	result := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		if !isPartial(entry.Method, entry.Progress) {
			result = append(result, entry)
		}
	}
	return result
}

func isPartial(method, progress string) bool {
	return method == "" || progress == "request_started"
}

// OnlyMethods returns a trace containing only the selected methods.
func (tr *Trace) OnlyMethods(methods ...grpclog.Method) *Trace {
	tr.t.Helper()

	allowed := map[string]bool{}
	for _, method := range methods {
		allowed[string(method)] = true
	}
	return tr.Where(func(entry Entry) bool {
		return allowed[entry.Method]
	})
}

// Where returns a trace containing only entries accepted by fn.
func (tr *Trace) Where(fn func(Entry) bool) *Trace {
	tr.t.Helper()

	entries := make([]Entry, 0, len(tr.entries))
	for _, entry := range tr.entries {
		cloned := cloneEntry(entry)
		if fn(cloned) {
			entries = append(entries, cloned)
		}
	}
	return &Trace{t: tr.t, entries: entries}
}

// Entries returns a copy of the selected trace entries.
func (tr *Trace) Entries() []Entry {
	tr.t.Helper()

	return cloneEntries(tr.entries)
}

// Replay replays the selected non-mutating provider calls against server.
func (tr *Trace) Replay(server pulumirpc.ResourceProviderServer) {
	tr.t.Helper()

	require.NoError(tr.t, validateReplayable(tr.entries))
	for _, entry := range tr.entries {
		bytes, err := json.Marshal(entry)
		require.NoError(tr.t, err)
		replay.Replay(tr.t, server, string(bytes))
	}
}

func validateReplayable(entries []Entry) error {
	if len(entries) == 0 {
		return errors.New("rpctrace: no entries selected for replay")
	}
	for _, entry := range entries {
		if !isReplayAllowed(entry.Method) {
			return fmt.Errorf("rpctrace: replay of method %s is not allowed by default", entry.Method)
		}
	}
	return nil
}

func isReplayAllowed(method string) bool {
	switch method {
	case string(grpclog.CheckConfig),
		string(grpclog.DiffConfig),
		string(grpclog.Configure),
		string(grpclog.Check),
		string(grpclog.Diff):
		return true
	default:
		return false
	}
}

func cloneEntries(entries []Entry) []Entry {
	result := make([]Entry, len(entries))
	for i, entry := range entries {
		result[i] = cloneEntry(entry)
	}
	return result
}

func cloneEntry(entry Entry) Entry {
	return Entry{
		Method:   entry.Method,
		Request:  cloneRawMessage(entry.Request),
		Response: cloneRawMessage(entry.Response),
		Errors:   append([]string(nil), entry.Errors...),
		Progress: entry.Progress,
	}
}

func cloneRawMessage(msg json.RawMessage) json.RawMessage {
	if msg == nil {
		return nil
	}
	return append(json.RawMessage(nil), msg...)
}
