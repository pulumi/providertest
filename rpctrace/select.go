package rpctrace

import (
	"strings"

	"github.com/pulumi/providertest/grpclog"
)

// ResourceTrace is a resource selector bound to a trace.
type ResourceTrace struct {
	trace *Trace
	match func(string) bool
}

// Call is one selected provider RPC entry.
type Call struct {
	t     *Trace
	entry Entry
}

// Calls is a selected set of provider RPC calls.
type Calls struct {
	trace *Trace
	calls []*Call
}

// ForURN selects resource RPC calls for an exact URN.
func (tr *Trace) ForURN(urn string) *ResourceTrace {
	tr.t.Helper()

	return &ResourceTrace{
		trace: tr,
		match: func(candidate string) bool {
			return candidate == urn
		},
	}
}

// ForResource selects resource RPC calls by type token and logical name.
func (tr *Trace) ForResource(typeToken, logicalName string) *ResourceTrace {
	tr.t.Helper()

	return &ResourceTrace{
		trace: tr,
		match: func(urn string) bool {
			actualType, actualName, ok := resourceURNParts(urn)
			return ok && actualType == typeToken && actualName == logicalName
		},
	}
}

// ForResourceWhere selects resource RPC calls whose URN matches fn.
func (tr *Trace) ForResourceWhere(fn func(urn string) bool) *ResourceTrace {
	tr.t.Helper()

	return &ResourceTrace{trace: tr, match: fn}
}

// Configure returns the single Configure call in the trace.
func (tr *Trace) Configure() *Call {
	tr.t.Helper()
	return tr.Configures().One()
}

// Configures returns all Configure calls in the trace.
func (tr *Trace) Configures() Calls {
	tr.t.Helper()
	return tr.methodCalls(grpclog.Configure)
}

// DiffConfig returns the single DiffConfig call in the trace.
func (tr *Trace) DiffConfig() *Call {
	tr.t.Helper()
	return tr.DiffConfigs().One()
}

// DiffConfigs returns all DiffConfig calls in the trace.
func (tr *Trace) DiffConfigs() Calls {
	tr.t.Helper()
	return tr.methodCalls(grpclog.DiffConfig)
}

// Check returns the single Check call selected for the resource.
func (r *ResourceTrace) Check() *Call {
	r.trace.t.Helper()
	return r.Checks().One()
}

// Checks returns all Check calls selected for the resource.
func (r *ResourceTrace) Checks() Calls {
	r.trace.t.Helper()
	return r.methodCalls(grpclog.Check)
}

// Diff returns the single Diff call selected for the resource.
func (r *ResourceTrace) Diff() *Call {
	r.trace.t.Helper()
	return r.Diffs().One()
}

// Diffs returns all Diff calls selected for the resource.
func (r *ResourceTrace) Diffs() Calls {
	r.trace.t.Helper()
	return r.methodCalls(grpclog.Diff)
}

// Read returns the single Read call selected for the resource.
func (r *ResourceTrace) Read() *Call {
	r.trace.t.Helper()
	return r.Reads().One()
}

// Reads returns all Read calls selected for the resource.
func (r *ResourceTrace) Reads() Calls {
	r.trace.t.Helper()
	return r.methodCalls(grpclog.Read)
}

// One returns the only call, failing when there are zero or multiple calls.
func (cs Calls) One() *Call {
	cs.trace.t.Helper()
	switch len(cs.calls) {
	case 0:
		cs.trace.t.Fatalf("rpctrace: expected one call, found none")
	case 1:
		return cs.calls[0]
	default:
		cs.trace.t.Fatalf("rpctrace: expected one call, found %d", len(cs.calls))
	}
	return nil
}

// First returns the first call, failing when there are no calls.
func (cs Calls) First() *Call {
	cs.trace.t.Helper()
	if len(cs.calls) == 0 {
		cs.trace.t.Fatalf("rpctrace: expected at least one call, found none")
	}
	return cs.calls[0]
}

// Last returns the last call, failing when there are no calls.
func (cs Calls) Last() *Call {
	cs.trace.t.Helper()
	if len(cs.calls) == 0 {
		cs.trace.t.Fatalf("rpctrace: expected at least one call, found none")
	}
	return cs.calls[len(cs.calls)-1]
}

// At returns the call at index, failing when index is out of range.
func (cs Calls) At(index int) *Call {
	cs.trace.t.Helper()
	if index < 0 || index >= len(cs.calls) {
		cs.trace.t.Fatalf("rpctrace: call index %d out of range for %d calls", index, len(cs.calls))
	}
	return cs.calls[index]
}

// Len returns the number of selected calls.
func (cs Calls) Len() int {
	return len(cs.calls)
}

// All returns copies of all selected calls.
func (cs Calls) All() []*Call {
	result := make([]*Call, len(cs.calls))
	for i, call := range cs.calls {
		result[i] = &Call{t: call.t, entry: cloneEntry(call.entry)}
	}
	return result
}

func (tr *Trace) methodCalls(method grpclog.Method) Calls {
	tr.t.Helper()

	var calls []*Call
	for _, entry := range tr.entries {
		if entry.Method == string(method) {
			calls = append(calls, &Call{t: tr, entry: cloneEntry(entry)})
		}
	}
	return Calls{trace: tr, calls: calls}
}

func (r *ResourceTrace) methodCalls(method grpclog.Method) Calls {
	r.trace.t.Helper()

	var calls []*Call
	for _, entry := range r.trace.entries {
		if entry.Method != string(method) {
			continue
		}
		urn, ok := jsonPath(r.trace.t, entry.Request, "urn")
		urnString, stringOK := urn.(string)
		if !ok || !stringOK || !r.match(urnString) {
			continue
		}
		calls = append(calls, &Call{t: r.trace, entry: cloneEntry(entry)})
	}
	return Calls{trace: r.trace, calls: calls}
}

func resourceURNParts(urn string) (typeToken string, logicalName string, ok bool) {
	parts := strings.Split(urn, "::")
	if len(parts) < 4 {
		return "", "", false
	}
	typeToken = parts[len(parts)-2]
	if i := strings.LastIndex(typeToken, "$"); i != -1 {
		typeToken = typeToken[i+1:]
	}
	return typeToken, parts[len(parts)-1], true
}
