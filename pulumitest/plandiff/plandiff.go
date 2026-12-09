package plandiff

import (
	"errors"
	"fmt"
	"maps"
	"slices"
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
	URN             resource.URN
	Type            tokens.Type
	Name            string
	Op              apitype.OpType
	Diff            *resource.ObjectDiff
	DetailedDiff    map[string]apitype.PropertyDiff
	ReplaceKeys     []string
	HiddenDiffs     []resource.PropertyPath
	IsRefresh       bool
	detailedReplace map[string]bool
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

// HasChanges reports whether the resource operation performs any change (i.e. not OpSame or an unchanged OpRead).
func (r *ResourceDiff) HasChanges() bool {
	if r.Op == "" || r.Op == apitype.OpSame {
		return false
	}
	if r.Op == apitype.OpRead {
		return r.HasPropertyDiffs()
	}
	return true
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
	slices.SortFunc(out, func(a, b PropertyChange) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

func (r *ResourceDiff) collectObjectDiff(prefix resource.PropertyPath, obj *resource.ObjectDiff, out *[]PropertyChange) {
	if obj == nil {
		return
	}
	for _, k := range obj.Adds.StableKeys() {
		p := slices.Concat(prefix, resource.PropertyPath{string(k)})
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeAdd,
			New:      obj.Adds[k],
			Replaces: r.isReplacePath(p),
		})
	}
	for _, k := range obj.Deletes.StableKeys() {
		p := slices.Concat(prefix, resource.PropertyPath{string(k)})
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeDelete,
			Old:      obj.Deletes[k],
			Replaces: r.isReplacePath(p),
		})
	}
	for _, k := range slices.Sorted(maps.Keys(obj.Updates)) {
		r.collectValueDiff(slices.Concat(prefix, resource.PropertyPath{string(k)}), obj.Updates[k], out)
	}
}

func (r *ResourceDiff) collectArrayDiff(prefix resource.PropertyPath, arr *resource.ArrayDiff, out *[]PropertyChange) {
	if arr == nil {
		return
	}
	for _, idx := range slices.Sorted(maps.Keys(arr.Adds)) {
		p := slices.Concat(prefix, resource.PropertyPath{idx})
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeAdd,
			New:      arr.Adds[idx],
			Replaces: r.isReplacePath(p),
		})
	}
	for _, idx := range slices.Sorted(maps.Keys(arr.Deletes)) {
		p := slices.Concat(prefix, resource.PropertyPath{idx})
		*out = append(*out, PropertyChange{
			Path:     p.String(),
			Kind:     ChangeDelete,
			Old:      arr.Deletes[idx],
			Replaces: r.isReplacePath(p),
		})
	}
	for _, idx := range slices.Sorted(maps.Keys(arr.Updates)) {
		r.collectValueDiff(slices.Concat(prefix, resource.PropertyPath{idx}), arr.Updates[idx], out)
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
	if len(r.detailedReplace) > 0 {
		if replaces, ok := r.detailedReplace[p.String()]; ok {
			return replaces
		}
		for i := len(p) - 1; i >= 1; i-- {
			if replaces, ok := r.detailedReplace[p[:i].String()]; ok {
				return replaces
			}
		}
		return false
	}
	pathStr := p.String()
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

func (r *ResourceDiff) leafOrSubpath(
	fullPath, rest resource.PropertyPath,
	kind PropertyChangeKind,
	val resource.PropertyValue,
) (PropertyChange, bool) {
	if len(rest) > 1 {
		var subFound bool
		val, subFound = rest[1:].Get(val)
		if !subFound {
			return PropertyChange{}, false
		}
	}
	pc := PropertyChange{
		Path:     fullPath.String(),
		Kind:     kind,
		Replaces: r.isReplacePath(fullPath),
	}
	if kind == ChangeAdd {
		pc.New = val
	} else {
		pc.Old = val
	}
	return pc, true
}

func lookupInMaps[K comparable](
	r *ResourceDiff,
	fullPath, rest resource.PropertyPath,
	key K,
	adds, deletes map[K]resource.PropertyValue,
	updates map[K]resource.ValueDiff,
) (PropertyChange, bool) {
	if val, found := adds[key]; found {
		return r.leafOrSubpath(fullPath, rest, ChangeAdd, val)
	}
	if val, found := deletes[key]; found {
		return r.leafOrSubpath(fullPath, rest, ChangeDelete, val)
	}
	if vd, found := updates[key]; found {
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

func (r *ResourceDiff) lookupInObject(fullPath, rest resource.PropertyPath, obj *resource.ObjectDiff) (PropertyChange, bool) {
	if obj == nil || len(rest) == 0 {
		return PropertyChange{}, false
	}
	keyStr, ok := rest[0].(string)
	if !ok {
		return PropertyChange{}, false
	}
	return lookupInMaps(r, fullPath, rest, resource.PropertyKey(keyStr), obj.Adds, obj.Deletes, obj.Updates)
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
		return lookupInMaps(r, fullPath, rest, idx, vd.Array.Adds, vd.Array.Deletes, vd.Array.Updates)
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
	Errors       []error
}

// Err returns the combined stream/decoding errors observed while capturing events, if any.
func (p *PlanDiff) Err() error {
	if p == nil {
		return nil
	}
	return errors.Join(p.Errors...)
}

// FromEvents constructs a PlanDiff from raw engine events emitted by a Pulumi operation.
func FromEvents(op Operation, evts []events.EngineEvent) *PlanDiff {
	pd := &PlanDiff{
		Operation: op,
		Events:    slices.Clone(evts),
	}

	stepIdxByURN := make(map[resource.URN]int)
	refreshIdxByURN := make(map[resource.URN]int)
	pendingRefresh := make(map[resource.URN]bool)

	for _, ev := range evts {
		if ev.Error != nil {
			pd.Errors = append(pd.Errors, ev.Error)
		}

		if ev.ResourcePreEvent != nil {
			md := ev.ResourcePreEvent.Metadata
			urn := resource.URN(md.URN)
			if md.Op == apitype.OpRefresh {
				pendingRefresh[urn] = true
				rd := resourceDiffFromMetadata(md, true)
				if idx, exists := refreshIdxByURN[urn]; exists {
					pd.RefreshSteps[idx] = mergeResourceDiff(pd.RefreshSteps[idx], rd)
				} else {
					refreshIdxByURN[urn] = len(pd.RefreshSteps)
					pd.RefreshSteps = append(pd.RefreshSteps, rd)
				}
				continue
			}

			delete(pendingRefresh, urn)
			rd := resourceDiffFromMetadata(md, false)
			if idx, exists := stepIdxByURN[rd.URN]; exists {
				pd.Steps[idx] = mergeResourceDiff(pd.Steps[idx], rd)
			} else {
				stepIdxByURN[rd.URN] = len(pd.Steps)
				pd.Steps = append(pd.Steps, rd)
			}
			continue
		}

		if ev.ResOutputsEvent != nil {
			md := ev.ResOutputsEvent.Metadata
			urn := resource.URN(md.URN)
			if pendingRefresh[urn] {
				delete(pendingRefresh, urn)
				rd := resourceDiffFromMetadata(md, true)
				if rd.Op == apitype.OpRefresh {
					switch {
					case md.Old != nil && md.New == nil:
						rd.Op = apitype.OpDelete
					case rd.HasPropertyDiffs():
						rd.Op = apitype.OpUpdate
					default:
						rd.Op = apitype.OpSame
					}
				}
				if idx, exists := refreshIdxByURN[urn]; exists {
					pd.RefreshSteps[idx] = rd
				} else {
					refreshIdxByURN[urn] = len(pd.RefreshSteps)
					pd.RefreshSteps = append(pd.RefreshSteps, rd)
				}
				continue
			}

			typ := tokens.Type(md.Type)
			if typ == "" && urn.IsValid() {
				typ = urn.Type()
			}
			if typ == tokens.RootStackType {
				outDiff, hiddenDiffs := TranslateStep(apitype.StepEventMetadata{
					Op:  apitype.OpRefresh,
					Old: md.Old,
					New: md.New,
				}, true)
				if idx, exists := stepIdxByURN[urn]; exists {
					if outDiff != nil || len(hiddenDiffs) > 0 {
						pd.Steps[idx].Diff = outDiff
						pd.Steps[idx].HiddenDiffs = hiddenDiffs
					}
				} else {
					rd := resourceDiffFromMetadata(md, false)
					rd.Diff = outDiff
					rd.HiddenDiffs = hiddenDiffs
					stepIdxByURN[urn] = len(pd.Steps)
					pd.Steps = append(pd.Steps, rd)
				}
				continue
			}

			if md.Op == apitype.OpImport || md.Op == apitype.OpImportReplacement || md.Op == apitype.OpRead {
				rd := resourceDiffFromMetadata(md, md.Op == apitype.OpRead)
				if idx, exists := stepIdxByURN[urn]; exists {
					pd.Steps[idx] = rd
				} else {
					stepIdxByURN[urn] = len(pd.Steps)
					pd.Steps = append(pd.Steps, rd)
				}
			}
			continue
		}

		if ev.ResOpFailedEvent != nil {
			delete(pendingRefresh, resource.URN(ev.ResOpFailedEvent.Metadata.URN))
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
	var detailedReplace map[string]bool
	if md.DetailedDiff != nil {
		detailedDiff = make(map[string]apitype.PropertyDiff, len(md.DetailedDiff))
		maps.Copy(detailedDiff, md.DetailedDiff)
		if len(md.DetailedDiff) > 0 {
			detailedReplace = make(map[string]bool, len(md.DetailedDiff))
			for rawPath, pd := range md.DetailedDiff {
				detailedReplace[canonicalPropertyPath(rawPath)] = isReplaceDiffKind(pd.Kind)
			}
		}
	}

	return &ResourceDiff{
		URN:             urn,
		Type:            typ,
		Name:            name,
		Op:              md.Op,
		Diff:            objDiff,
		DetailedDiff:    detailedDiff,
		ReplaceKeys:     replaceKeys,
		HiddenDiffs:     hiddenDiffs,
		IsRefresh:       isRefresh,
		detailedReplace: detailedReplace,
	}
}

func canonicalPropertyPath(raw string) string {
	elems, err := resource.ParsePropertyPath(raw)
	if err != nil {
		return raw
	}
	return elems.String()
}

func collectReplaceKeys(md apitype.StepEventMetadata) []string {
	var keys []string
	for _, k := range md.Keys {
		if k != "" {
			keys = append(keys, k)
		}
	}
	for path, pd := range md.DetailedDiff {
		if path != "" && isReplaceDiffKind(pd.Kind) {
			keys = append(keys, canonicalPropertyPath(path))
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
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
	if len(source.ReplaceKeys) == 0 {
		return
	}
	target.ReplaceKeys = append(target.ReplaceKeys, source.ReplaceKeys...)
	slices.Sort(target.ReplaceKeys)
	target.ReplaceKeys = slices.Compact(target.ReplaceKeys)
}

func (p *PlanDiff) activeSteps() []*ResourceDiff {
	if p == nil {
		return nil
	}
	if p.Operation != OpRefresh {
		return p.Steps
	}
	if len(p.Steps) == 0 {
		return p.RefreshSteps
	}
	seen := make(map[resource.URN]struct{}, len(p.RefreshSteps))
	out := make([]*ResourceDiff, 0, len(p.RefreshSteps)+len(p.Steps))
	for _, r := range p.RefreshSteps {
		seen[r.URN] = struct{}{}
		out = append(out, r)
	}
	for _, r := range p.Steps {
		if _, ok := seen[r.URN]; !ok {
			out = append(out, r)
		}
	}
	return out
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

	var userMatches, otherMatches []*ResourceDiff
	for _, r := range p.activeSteps() {
		if r.Name != nameOrURN {
			continue
		}
		if r.IsUserResource() {
			userMatches = append(userMatches, r)
		} else {
			otherMatches = append(otherMatches, r)
		}
	}

	matches := userMatches
	if len(matches) == 0 {
		matches = otherMatches
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		urns := make([]string, len(matches))
		for i, m := range matches {
			urns[i] = string(m.URN)
		}
		kind := "resources"
		if len(userMatches) > 1 {
			kind = "user resources"
		}
		return nil, fmt.Errorf("multiple %s named %q (%s); use ResourceByURN or ResourceByTypeAndName", kind, nameOrURN, strings.Join(urns, ", "))
	}

	available := make([]string, 0, len(p.Resources()))
	for _, r := range p.Resources() {
		available = append(available, fmt.Sprintf("%s (%s)", r.Name, r.Type))
	}
	return nil, fmt.Errorf("resource %q not found in %s diff (available user resources: %v)", nameOrURN, p.Operation, available)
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
	if p.Operation != OpRefresh {
		for _, r := range p.RefreshSteps {
			if r.HasChanges() || r.HasPropertyDiffs() {
				refreshChanged = append(refreshChanged, "  "+r.String())
			}
		}
	}

	if len(changed) == 0 && len(refreshChanged) == 0 && len(p.Errors) == 0 {
		return fmt.Sprintf("%s: no changes", p.Operation)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s:", p.Operation)
	for _, err := range p.Errors {
		fmt.Fprintf(&b, "\n  error: %v", err)
	}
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
