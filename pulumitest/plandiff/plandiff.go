package plandiff

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/providers"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/tokens"
)

// Operation identifies the Pulumi command that produced a PlanDiff.
type Operation string

const (
	OpPreview Operation = "preview"
	OpUp      Operation = "up"
	OpRefresh Operation = "refresh"
	OpDestroy Operation = "destroy"
)

// PropertyChangeKind identifies whether a property was added, deleted, or updated.
type PropertyChangeKind string

const (
	ChangeAdd    PropertyChangeKind = "add"
	ChangeDelete PropertyChangeKind = "delete"
	ChangeUpdate PropertyChangeKind = "update"
)

// PropertyChange describes a single property diff entry on a resource.
type PropertyChange struct {
	Path     string
	Kind     PropertyChangeKind
	Old      resource.PropertyValue
	New      resource.PropertyValue
	Replaces bool
}

// Change describes an expected property update's old and new values.
type Change struct {
	Old any
	New any
}

// Expect describes the exact leaf property diffs expected on a resource.
type Expect struct {
	Adds    map[string]any
	Deletes map[string]any
	Updates map[string]Change
}

// ResourceDiff holds the user-facing diff for a single resource step.
type ResourceDiff struct {
	URN          resource.URN
	Type         tokens.Type
	Name         string
	Op           apitype.OpType
	Diff         *resource.ObjectDiff
	DetailedDiff map[string]apitype.PropertyDiff
	ReplaceKeys  []string
	HiddenDiffs  []resource.PropertyPath
	IsRefresh    bool
}

// IsStack reports whether this resource is the root Pulumi stack resource.
func (r *ResourceDiff) IsStack() bool {
	return r.Type == tokens.RootStackType
}

// IsProvider reports whether this resource is a Pulumi provider resource.
func (r *ResourceDiff) IsProvider() bool {
	return providers.IsProviderType(r.Type)
}

// IsUserResource reports whether this resource is neither the root stack nor a provider.
func (r *ResourceDiff) IsUserResource() bool {
	return !r.IsStack() && !r.IsProvider()
}

// HasChanges reports whether the resource operation performs any change (i.e. not OpSame).
func (r *ResourceDiff) HasChanges() bool {
	return r.Op != "" && r.Op != apitype.OpSame
}

// HasPropertyDiffs reports whether the translated user-facing ObjectDiff contains any property changes.
func (r *ResourceDiff) HasPropertyDiffs() bool {
	return r.Diff != nil && r.Diff.AnyChanges()
}

// PropertyDiffs returns all leaf property changes in deterministic path order.
func (r *ResourceDiff) PropertyDiffs() []PropertyChange {
	if r == nil || r.Diff == nil {
		return nil
	}
	var out []PropertyChange
	r.collectObjectDiff(nil, r.Diff, &out)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out
}

func (r *ResourceDiff) collectObjectDiff(prefix resource.PropertyPath, obj *resource.ObjectDiff, out *[]PropertyChange) {
	if obj == nil {
		return
	}
	for _, k := range obj.Adds.StableKeys() {
		p := appendPath(prefix, string(k))
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeAdd,
			New:      obj.Adds[k],
			Replaces: r.isReplacePath(p),
		})
	}
	for _, k := range obj.Deletes.StableKeys() {
		p := appendPath(prefix, string(k))
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeDelete,
			Old:      obj.Deletes[k],
			Replaces: r.isReplacePath(p),
		})
	}
	updKeys := make([]resource.PropertyKey, 0, len(obj.Updates))
	for k := range obj.Updates {
		updKeys = append(updKeys, k)
	}
	sort.Slice(updKeys, func(i, j int) bool {
		return updKeys[i] < updKeys[j]
	})
	for _, k := range updKeys {
		p := appendPath(prefix, string(k))
		r.collectValueDiff(p, obj.Updates[k], out)
	}
}

func (r *ResourceDiff) collectArrayDiff(prefix resource.PropertyPath, arr *resource.ArrayDiff, out *[]PropertyChange) {
	if arr == nil {
		return
	}
	addIdx := sortedIntKeys(arr.Adds)
	for _, idx := range addIdx {
		p := appendPath(prefix, idx)
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeAdd,
			New:      arr.Adds[idx],
			Replaces: r.isReplacePath(p),
		})
	}
	delIdx := sortedIntKeys(arr.Deletes)
	for _, idx := range delIdx {
		p := appendPath(prefix, idx)
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeDelete,
			Old:      arr.Deletes[idx],
			Replaces: r.isReplacePath(p),
		})
	}
	updIdx := make([]int, 0, len(arr.Updates))
	for idx := range arr.Updates {
		updIdx = append(updIdx, idx)
	}
	sort.Ints(updIdx)
	for _, idx := range updIdx {
		p := appendPath(prefix, idx)
		r.collectValueDiff(p, arr.Updates[idx], out)
	}
}

func (r *ResourceDiff) collectValueDiff(p resource.PropertyPath, vd resource.ValueDiff, out *[]PropertyChange) {
	if vd.Object != nil && vd.Object.AnyChanges() {
		r.collectObjectDiff(p, vd.Object, out)
		return
	}
	if vd.Array != nil && (len(vd.Array.Adds) > 0 || len(vd.Array.Deletes) > 0 || len(vd.Array.Updates) > 0) {
		r.collectArrayDiff(p, vd.Array, out)
		return
	}
	*out = append(*out, PropertyChange{
		Path:     p.String(),
		Kind:     ChangeUpdate,
		Old:      vd.Old,
		New:      vd.New,
		Replaces: r.isReplacePath(p),
	})
}

func (r *ResourceDiff) isReplacePath(p resource.PropertyPath) bool {
	if len(p) == 0 {
		return false
	}
	pathStr := p.String()
	if pd, ok := r.DetailedDiff[pathStr]; ok {
		if isReplaceDiffKind(pd.Kind) {
			return true
		}
	}
	topKey := fmt.Sprint(p[0])
	for _, rk := range r.ReplaceKeys {
		if rk == pathStr || rk == topKey {
			return true
		}
	}
	return false
}

// LookupProperty looks up a property diff by Pulumi PropertyPath (e.g. "tagsAll.env"
// or `tagsAll["aws:cloudformation:stack-name"]` or "rules[0].port").
func (r *ResourceDiff) LookupProperty(path string) (PropertyChange, bool) {
	if r == nil || r.Diff == nil {
		return PropertyChange{}, false
	}
	elems, err := resource.ParsePropertyPath(path)
	if err != nil {
		elems = resource.PropertyPath{path}
	}
	if len(elems) == 0 {
		return PropertyChange{}, false
	}
	return r.lookupInObject(elems, elems, r.Diff)
}

func (r *ResourceDiff) lookupInObject(fullPath, rest resource.PropertyPath, obj *resource.ObjectDiff) (PropertyChange, bool) {
	if obj == nil || len(rest) == 0 {
		return PropertyChange{}, false
	}
	keyStr, ok := rest[0].(string)
	if !ok {
		return PropertyChange{}, false
	}
	k := resource.PropertyKey(keyStr)

	if val, found := obj.Adds[k]; found {
		if len(rest) == 1 {
			return PropertyChange{
				Path:     fullPath.String(),
				Kind:     ChangeAdd,
				New:      val,
				Replaces: r.isReplacePath(fullPath),
			}, true
		}
		if subVal, subFound := rest[1:].Get(val); subFound {
			return PropertyChange{
				Path:     fullPath.String(),
				Kind:     ChangeAdd,
				New:      subVal,
				Replaces: r.isReplacePath(fullPath),
			}, true
		}
		return PropertyChange{}, false
	}

	if val, found := obj.Deletes[k]; found {
		if len(rest) == 1 {
			return PropertyChange{
				Path:     fullPath.String(),
				Kind:     ChangeDelete,
				Old:      val,
				Replaces: r.isReplacePath(fullPath),
			}, true
		}
		if subVal, subFound := rest[1:].Get(val); subFound {
			return PropertyChange{
				Path:     fullPath.String(),
				Kind:     ChangeDelete,
				Old:      subVal,
				Replaces: r.isReplacePath(fullPath),
			}, true
		}
		return PropertyChange{}, false
	}

	if vd, found := obj.Updates[k]; found {
		if len(rest) == 1 {
			return PropertyChange{
				Path:     fullPath.String(),
				Kind:     ChangeUpdate,
				Old:      vd.Old,
				New:      vd.New,
				Replaces: r.isReplacePath(fullPath),
			}, true
		}
		return r.lookupInValue(fullPath, rest[1:], vd)
	}

	return PropertyChange{}, false
}

func (r *ResourceDiff) lookupInValue(fullPath, rest resource.PropertyPath, vd resource.ValueDiff) (PropertyChange, bool) {
	if len(rest) == 0 {
		return PropertyChange{
			Path:     fullPath.String(),
			Kind:     ChangeUpdate,
			Old:      vd.Old,
			New:      vd.New,
			Replaces: r.isReplacePath(fullPath),
		}, true
	}
	if vd.Object != nil {
		return r.lookupInObject(fullPath, rest, vd.Object)
	}
	if vd.Array != nil {
		idx, ok := rest[0].(int)
		if !ok {
			return PropertyChange{}, false
		}
		if val, found := vd.Array.Adds[idx]; found {
			if len(rest) == 1 {
				return PropertyChange{
					Path:     fullPath.String(),
					Kind:     ChangeAdd,
					New:      val,
					Replaces: r.isReplacePath(fullPath),
				}, true
			}
			if subVal, subFound := rest[1:].Get(val); subFound {
				return PropertyChange{
					Path:     fullPath.String(),
					Kind:     ChangeAdd,
					New:      subVal,
					Replaces: r.isReplacePath(fullPath),
				}, true
			}
			return PropertyChange{}, false
		}
		if val, found := vd.Array.Deletes[idx]; found {
			if len(rest) == 1 {
				return PropertyChange{
					Path:     fullPath.String(),
					Kind:     ChangeDelete,
					Old:      val,
					Replaces: r.isReplacePath(fullPath),
				}, true
			}
			if subVal, subFound := rest[1:].Get(val); subFound {
				return PropertyChange{
					Path:     fullPath.String(),
					Kind:     ChangeDelete,
					Old:      subVal,
					Replaces: r.isReplacePath(fullPath),
				}, true
			}
			return PropertyChange{}, false
		}
		if subVD, found := vd.Array.Updates[idx]; found {
			if len(rest) == 1 {
				return PropertyChange{
					Path:     fullPath.String(),
					Kind:     ChangeUpdate,
					Old:      subVD.Old,
					New:      subVD.New,
					Replaces: r.isReplacePath(fullPath),
				}, true
			}
			return r.lookupInValue(fullPath, rest[1:], subVD)
		}
	}
	return PropertyChange{}, false
}

// String returns a deterministic human-readable summary of this resource diff.
func (r *ResourceDiff) String() string {
	if r == nil {
		return "<nil>"
	}
	var b strings.Builder
	prefix := " "
	switch r.Op {
	case apitype.OpCreate, apitype.OpCreateReplacement:
		prefix = "+"
	case apitype.OpDelete, apitype.OpDeleteReplaced, apitype.OpDiscardReplaced:
		prefix = "-"
	case apitype.OpUpdate:
		prefix = "~"
	case apitype.OpReplace:
		prefix = "+-"
	case apitype.OpRefresh:
		prefix = "↻"
	}
	fmt.Fprintf(&b, "%s %s (%s) [%s]", prefix, r.Type, r.Name, r.Op)
	if len(r.ReplaceKeys) > 0 {
		fmt.Fprintf(&b, " replaceKeys=%v", r.ReplaceKeys)
	}
	for _, c := range r.PropertyDiffs() {
		replaceNote := ""
		if c.Replaces {
			replaceNote = " [replace]"
		}
		switch c.Kind {
		case ChangeAdd:
			fmt.Fprintf(&b, "\n    + %s: %s%s", c.Path, FormatValue(c.New), replaceNote)
		case ChangeDelete:
			fmt.Fprintf(&b, "\n    - %s: %s%s", c.Path, FormatValue(c.Old), replaceNote)
		case ChangeUpdate:
			fmt.Fprintf(&b, "\n    ~ %s: %s -> %s%s", c.Path, FormatValue(c.Old), FormatValue(c.New), replaceNote)
		}
	}
	return b.String()
}

// PlanDiff contains the translated user-facing diffs captured from a Pulumi operation.
type PlanDiff struct {
	Operation    Operation
	Steps        []*ResourceDiff
	RefreshSteps []*ResourceDiff
	Events       []events.EngineEvent
}

// FromEvents constructs a PlanDiff from raw engine events emitted by a Pulumi operation.
func FromEvents(op Operation, evts []events.EngineEvent) *PlanDiff {
	pd := &PlanDiff{
		Operation: op,
		Events:    slices.Clone(evts),
	}

	stepIdxByURN := make(map[resource.URN]int)
	refreshIdxByURN := make(map[resource.URN]int)

	for _, ev := range evts {
		if ev.ResourcePreEvent == nil {
			continue
		}
		md := ev.ResourcePreEvent.Metadata
		isRefresh := md.Op == apitype.OpRefresh
		rd := resourceDiffFromMetadata(md, isRefresh)

		if isRefresh {
			if idx, exists := refreshIdxByURN[rd.URN]; exists {
				pd.RefreshSteps[idx] = mergeResourceDiff(pd.RefreshSteps[idx], rd)
			} else {
				refreshIdxByURN[rd.URN] = len(pd.RefreshSteps)
				pd.RefreshSteps = append(pd.RefreshSteps, rd)
			}
			continue
		}

		if idx, exists := stepIdxByURN[rd.URN]; exists {
			pd.Steps[idx] = mergeResourceDiff(pd.Steps[idx], rd)
		} else {
			stepIdxByURN[rd.URN] = len(pd.Steps)
			pd.Steps = append(pd.Steps, rd)
		}
	}

	return pd
}

func resourceDiffFromMetadata(md apitype.StepEventMetadata, isRefresh bool) *ResourceDiff {
	urn := resource.URN(md.URN)
	typ := tokens.Type(md.Type)
	name := md.URN
	if urn.IsValid() {
		if typ == "" {
			typ = urn.Type()
		}
		name = urn.Name()
	}

	objDiff, hiddenDiffs := TranslateStep(md, isRefresh)
	replaceKeys := collectReplaceKeys(md)

	var detailedDiff map[string]apitype.PropertyDiff
	if md.DetailedDiff != nil {
		detailedDiff = make(map[string]apitype.PropertyDiff, len(md.DetailedDiff))
		maps.Copy(detailedDiff, md.DetailedDiff)
	}

	return &ResourceDiff{
		URN:          urn,
		Type:         typ,
		Name:         name,
		Op:           md.Op,
		Diff:         objDiff,
		DetailedDiff: detailedDiff,
		ReplaceKeys:  replaceKeys,
		HiddenDiffs:  hiddenDiffs,
		IsRefresh:    isRefresh,
	}
}

func collectReplaceKeys(md apitype.StepEventMetadata) []string {
	seen := make(map[string]struct{})
	var keys []string
	add := func(k string) {
		if k == "" {
			return
		}
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	for _, k := range md.Keys {
		add(k)
	}
	for path, pd := range md.DetailedDiff {
		if isReplaceDiffKind(pd.Kind) {
			add(path)
		}
	}
	sort.Strings(keys)
	return keys
}

func isReplaceDiffKind(k apitype.DiffKind) bool {
	return k == apitype.DiffAddReplace ||
		k == apitype.DiffDeleteReplace ||
		k == apitype.DiffUpdateReplace
}

func isReplaceSubOp(op apitype.OpType) bool {
	return op == apitype.OpCreateReplacement ||
		op == apitype.OpDeleteReplaced ||
		op == apitype.OpDiscardReplaced
}

func mergeResourceDiff(existing, next *ResourceDiff) *ResourceDiff {
	if existing == nil {
		return next
	}
	if next == nil {
		return existing
	}

	// Consolidate OpReplace with its paired OpCreateReplacement / OpDeleteReplaced / OpDiscardReplaced sub-steps.
	if existing.Op == apitype.OpReplace && isReplaceSubOp(next.Op) {
		backfillDiffMetadata(existing, next)
		return existing
	}
	if isReplaceSubOp(existing.Op) && next.Op == apitype.OpReplace {
		backfillDiffMetadata(next, existing)
		return next
	}

	if existing.Op == apitype.OpSame && next.Op != apitype.OpSame {
		return next
	}
	if existing.Op != apitype.OpSame && next.Op == apitype.OpSame {
		return existing
	}
	return next
}

func backfillDiffMetadata(target, source *ResourceDiff) {
	if target.Diff == nil && source.Diff != nil {
		target.Diff = source.Diff
	}
	if len(target.DetailedDiff) == 0 && len(source.DetailedDiff) > 0 {
		target.DetailedDiff = source.DetailedDiff
	}
	if len(target.HiddenDiffs) == 0 && len(source.HiddenDiffs) > 0 {
		target.HiddenDiffs = source.HiddenDiffs
	}
	if len(source.ReplaceKeys) > 0 {
		seen := make(map[string]struct{}, len(target.ReplaceKeys)+len(source.ReplaceKeys))
		for _, k := range target.ReplaceKeys {
			seen[k] = struct{}{}
		}
		for _, k := range source.ReplaceKeys {
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				target.ReplaceKeys = append(target.ReplaceKeys, k)
			}
		}
		sort.Strings(target.ReplaceKeys)
	}
}

func (p *PlanDiff) activeSteps() []*ResourceDiff {
	if p == nil {
		return nil
	}
	if p.Operation == OpRefresh && len(p.Steps) == 0 {
		return p.RefreshSteps
	}
	return p.Steps
}

// Resources returns all user resources (excluding stack and provider resources) from the primary step list.
func (p *PlanDiff) Resources() []*ResourceDiff {
	var out []*ResourceDiff
	for _, r := range p.activeSteps() {
		if r.IsUserResource() {
			out = append(out, r)
		}
	}
	return out
}

// AllResources returns all resources (including stack and provider resources) from the primary step list.
func (p *PlanDiff) AllResources() []*ResourceDiff {
	steps := p.activeSteps()
	if len(steps) == 0 {
		return nil
	}
	return slices.Clone(steps)
}

// ProviderResources returns all provider resources from the primary step list.
func (p *PlanDiff) ProviderResources() []*ResourceDiff {
	var out []*ResourceDiff
	for _, r := range p.activeSteps() {
		if r.IsProvider() {
			out = append(out, r)
		}
	}
	return out
}

// RefreshResources returns all user resources from the refresh step list (e.g. during `pulumi preview --refresh` or `pulumi refresh`).
func (p *PlanDiff) RefreshResources() []*ResourceDiff {
	if p == nil {
		return nil
	}
	var out []*ResourceDiff
	for _, r := range p.RefreshSteps {
		if r.IsUserResource() {
			out = append(out, r)
		}
	}
	return out
}

// ResourceByURN looks up a resource by its exact URN across primary and refresh steps.
func (p *PlanDiff) ResourceByURN(urn string) (*ResourceDiff, bool) {
	if p == nil {
		return nil, false
	}
	for _, r := range p.activeSteps() {
		if string(r.URN) == urn {
			return r, true
		}
	}
	for _, r := range p.RefreshSteps {
		if string(r.URN) == urn {
			return r, true
		}
	}
	return nil, false
}

// ResourceByTypeAndName looks up a resource by type token and logical name.
func (p *PlanDiff) ResourceByTypeAndName(typ, name string) (*ResourceDiff, bool) {
	if p == nil {
		return nil, false
	}
	for _, r := range p.activeSteps() {
		if string(r.Type) == typ && r.Name == name {
			return r, true
		}
	}
	return nil, false
}

// Resource resolves a resource by exact URN (if prefixed with "urn:pulumi:") or unique logical name.
// Returns a descriptive error if not found or if multiple user resources share the same name.
func (p *PlanDiff) Resource(nameOrURN string) (*ResourceDiff, error) {
	if p == nil {
		return nil, fmt.Errorf("plan diff is nil")
	}
	if strings.HasPrefix(nameOrURN, "urn:pulumi:") {
		if r, ok := p.ResourceByURN(nameOrURN); ok {
			return r, nil
		}
		return nil, fmt.Errorf("resource with URN %q not found in %s diff", nameOrURN, p.Operation)
	}

	var matches []*ResourceDiff
	for _, r := range p.Resources() {
		if r.Name == nameOrURN {
			matches = append(matches, r)
		}
	}

	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		// Fall back to provider/stack resources if explicitly named.
		var nonUserMatches []*ResourceDiff
		for _, r := range p.activeSteps() {
			if !r.IsUserResource() && r.Name == nameOrURN {
				nonUserMatches = append(nonUserMatches, r)
			}
		}
		if len(nonUserMatches) == 1 {
			return nonUserMatches[0], nil
		}
		if len(nonUserMatches) > 1 {
			urns := make([]string, len(nonUserMatches))
			for i, m := range nonUserMatches {
				urns[i] = string(m.URN)
			}
			return nil, fmt.Errorf("multiple resources named %q (%s); use ResourceByURN or ResourceByTypeAndName", nameOrURN, strings.Join(urns, ", "))
		}
		available := make([]string, 0, len(p.Resources()))
		for _, r := range p.Resources() {
			available = append(available, fmt.Sprintf("%s (%s)", r.Name, r.Type))
		}
		return nil, fmt.Errorf("resource %q not found in %s diff (available user resources: %v)", nameOrURN, p.Operation, available)
	default:
		urns := make([]string, len(matches))
		for i, m := range matches {
			urns[i] = string(m.URN)
		}
		return nil, fmt.Errorf("multiple user resources named %q (%s); use ResourceByURN or ResourceByTypeAndName", nameOrURN, strings.Join(urns, ", "))
	}
}

// String renders a deterministic multi-line summary of the PlanDiff.
func (p *PlanDiff) String() string {
	if p == nil {
		return "<nil>"
	}
	var changed []string
	for _, r := range p.activeSteps() {
		if r.HasChanges() || r.HasPropertyDiffs() {
			changed = append(changed, "  "+r.String())
		}
	}
	var refreshChanged []string
	if p.Operation != OpRefresh || len(p.Steps) > 0 {
		for _, r := range p.RefreshSteps {
			if r.HasChanges() || r.HasPropertyDiffs() {
				refreshChanged = append(refreshChanged, "  "+r.String())
			}
		}
	}

	if len(changed) == 0 && len(refreshChanged) == 0 {
		return fmt.Sprintf("%s: no changes", p.Operation)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s:", p.Operation)
	for _, line := range changed {
		b.WriteByte('\n')
		b.WriteString(line)
	}
	if len(refreshChanged) > 0 {
		b.WriteString("\nrefresh:")
		for _, line := range refreshChanged {
			b.WriteByte('\n')
			b.WriteString(line)
		}
	}
	return b.String()
}

func appendPath(prefix resource.PropertyPath, elem any) resource.PropertyPath {
	out := make(resource.PropertyPath, len(prefix)+1)
	copy(out, prefix)
	out[len(prefix)] = elem
	return out
}

func sortedIntKeys(m map[int]resource.PropertyValue) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}
