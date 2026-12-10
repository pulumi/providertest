package rpctrace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pulumi/providertest/grpclog"
	"github.com/pulumi/providertest/pulumitest/sanitize"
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

// WriteOptions controls how Trace.WriteFile writes fixtures.
type WriteOptions struct {
	Overwrite    bool
	SkipSanitize bool
}

// ReplayOption controls which provider RPCs Trace.Replay may execute.
type ReplayOption func(*replayOptions)

type replayOptions struct {
	allowRead        bool
	allowInvoke      bool
	allowSideEffects bool
}

// EntryTransform returns a transformed copy of one trace entry.
type EntryTransform func(Entry) (Entry, error)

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

// Transform returns a trace with transforms applied to copies of the selected entries.
func (tr *Trace) Transform(transforms ...EntryTransform) *Trace {
	tr.t.Helper()

	entries := cloneEntries(tr.entries)
	for i, entry := range entries {
		var err error
		for _, transform := range transforms {
			entry, err = transform(cloneEntry(entry))
			require.NoError(tr.t, err)
		}
		entries[i] = cloneEntry(entry)
	}
	return &Trace{t: tr.t, entries: entries}
}

// WriteFile writes the selected trace as canonical newline-delimited JSON.
// Writes are sanitized by default and refuse to overwrite existing files unless
// opts.Overwrite is true.
func (tr *Trace) WriteFile(path string, opts WriteOptions) {
	tr.t.Helper()

	require.NoError(tr.t, validateWriteFile(path, opts))
	entries := cloneEntries(tr.entries)
	if !opts.SkipSanitize {
		for i := range entries {
			entries[i].Request = sanitize.SanitizeSecretsInGrpcLog(entries[i].Request)
			entries[i].Response = sanitize.SanitizeSecretsInGrpcLog(entries[i].Response)
		}
	}
	bytes, err := marshalEntries(entries)
	require.NoError(tr.t, err)
	require.NoError(tr.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(tr.t, os.WriteFile(path, bytes, 0o600))
}

func validateWriteFile(path string, opts WriteOptions) error {
	if opts.Overwrite {
		return nil
	}
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return fmt.Errorf("rpctrace: refusing to overwrite existing fixture %s", path)
	case os.IsNotExist(err):
		return nil
	default:
		return err
	}
}

// Replay replays the selected non-mutating provider calls against server.
func (tr *Trace) Replay(server pulumirpc.ResourceProviderServer, opts ...ReplayOption) {
	tr.t.Helper()

	options := replayOptions{}
	for _, opt := range opts {
		opt(&options)
	}
	require.NoError(tr.t, validateReplayable(tr.entries, options))
	for _, entry := range tr.entries {
		bytes, err := json.Marshal(entry)
		require.NoError(tr.t, err)
		replay.Replay(tr.t, server, string(bytes))
	}
}

// AllowRead allows Trace.Replay to execute Read RPCs.
func AllowRead() ReplayOption {
	return func(opts *replayOptions) {
		opts.allowRead = true
	}
}

// AllowInvoke allows Trace.Replay to execute Invoke RPCs.
func AllowInvoke() ReplayOption {
	return func(opts *replayOptions) {
		opts.allowInvoke = true
	}
}

// AllowSideEffects allows Trace.Replay to execute Create, Update, and Delete RPCs.
func AllowSideEffects() ReplayOption {
	return func(opts *replayOptions) {
		opts.allowSideEffects = true
	}
}

func validateReplayable(entries []Entry, opts replayOptions) error {
	if len(entries) == 0 {
		return errors.New("rpctrace: no entries selected for replay")
	}
	for _, entry := range entries {
		if !isReplayAllowed(entry.Method, opts) {
			return fmt.Errorf("rpctrace: replay of method %s is not allowed by default", entry.Method)
		}
	}
	return nil
}

func isReplayAllowed(method string, opts replayOptions) bool {
	switch method {
	case string(grpclog.CheckConfig),
		string(grpclog.DiffConfig),
		string(grpclog.Configure),
		string(grpclog.Check),
		string(grpclog.Diff):
		return true
	case string(grpclog.Read):
		return opts.allowRead
	case string(grpclog.Invoke):
		return opts.allowInvoke
	case string(grpclog.Create),
		string(grpclog.Update),
		string(grpclog.Delete):
		return opts.allowSideEffects
	default:
		return false
	}
}

func marshalEntries(entries []Entry) ([]byte, error) {
	var bytes []byte
	for i, entry := range entries {
		entryBytes, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		bytes = append(bytes, entryBytes...)
		if i < len(entries)-1 {
			bytes = append(bytes, '\n')
		}
	}
	return bytes, nil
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
