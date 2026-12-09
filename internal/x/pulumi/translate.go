// Copyright 2025, Pulumi Corporation.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pulumi

import (
	"cmp"
	"maps"
	"slices"

	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
)

// TranslateStep converts a StepEventMetadata into a user-facing ObjectDiff and
// sorted, deduplicated list of hidden property paths.
//
// When md.DetailedDiff is non-nil, it matches upstream Pulumi's
// pkg/engine/detailedDiff.go:TranslateDetailedDiff, translating the provider's
// DetailedDiff paths against Old.Outputs (or Old.Inputs when InputDiff is true)
// and New.Inputs (or New.Outputs when refresh is true and InputDiff is false).
//
// When md.DetailedDiff is nil, it falls back to diffing Old/New Inputs (or
// Outputs for refresh operations).
func TranslateStep(md apitype.StepEventMetadata, refresh bool) (*resource.ObjectDiff, []resource.PropertyPath) {
	var oldInputs, oldOutputs, newInputs, newOutputs resource.PropertyMap
	if md.Old != nil {
		oldInputs = DecodePropertyMap(md.Old.Inputs)
		oldOutputs = DecodePropertyMap(md.Old.Outputs)
	}
	if md.New != nil {
		newInputs = DecodePropertyMap(md.New.Inputs)
		newOutputs = DecodePropertyMap(md.New.Outputs)
	}

	var hiddenPaths []resource.PropertyPath
	if md.New != nil {
		hiddenPaths = md.New.HideDiffs
	} else if md.Old != nil {
		hiddenPaths = md.Old.HideDiffs
	}

	var hiddenDiffs []resource.PropertyPath
	var ignoreHidden resource.IgnorePathFunc
	if len(hiddenPaths) > 0 {
		ignoreHidden = func(p resource.PropertyPath) bool {
			for _, hp := range hiddenPaths {
				if hp.Contains(p) {
					hiddenDiffs = append(hiddenDiffs, hp)
					return true
				}
			}
			return false
		}
	}

	if md.DetailedDiff != nil {
		if len(md.DetailedDiff) == 0 {
			return nil, nil
		}

		var rootDiff resource.ValueDiff
		for _, rawPath := range slices.Sorted(maps.Keys(md.DetailedDiff)) {
			pdiff := md.DetailedDiff[rawPath]
			elements, err := resource.ParsePropertyPath(rawPath)
			if err != nil {
				elements = resource.PropertyPath{rawPath}
			}

			if ignoreHidden != nil && ignoreHidden(elements) {
				continue
			}

			olds := resource.NewObjectProperty(oldOutputs)
			if pdiff.InputDiff {
				olds = resource.NewObjectProperty(oldInputs)
			}

			news := resource.NewObjectProperty(newInputs)
			if refresh && !pdiff.InputDiff {
				news = resource.NewObjectProperty(newOutputs)
			}

			addDiff(elements, elements, pdiff.Kind, &rootDiff, olds, news, ignoreHidden, &hiddenDiffs)
		}

		if rootDiff.Object != nil && !rootDiff.Object.AnyChanges() {
			return nil, dedupeSortedPaths(hiddenDiffs)
		}
		return rootDiff.Object, dedupeSortedPaths(hiddenDiffs)
	}

	diffOpts := []resource.DiffOption{
		resource.IgnoreKeyFunc(resource.IsInternalPropertyKey),
	}
	if ignoreHidden != nil {
		diffOpts = append(diffOpts, ignoreHidden)
	}

	filterDiffs := diffOpts
	if len(md.Diffs) > 0 {
		filterDiffs = append(slices.Clone(diffOpts), resource.IgnorePathFunc(func(p resource.PropertyPath) bool {
			if len(p) != 1 {
				return false
			}
			k, ok := p[0].(string)
			return ok && !slices.Contains(md.Diffs, k)
		}))
	}

	var objDiff *resource.ObjectDiff
	switch {
	case md.Op == apitype.OpSame:
		return nil, nil
	case md.Op == apitype.OpCreate || md.Op == apitype.OpCreateReplacement:
		objDiff = (resource.PropertyMap{}).DiffWithOptions(newInputs, diffOpts...)
	case md.Op == apitype.OpDelete || md.Op == apitype.OpDeleteReplaced || md.Op == apitype.OpDiscardReplaced:
		olds := oldInputs
		if len(olds) == 0 {
			olds = oldOutputs
		}
		objDiff = olds.DiffWithOptions(resource.PropertyMap{}, diffOpts...)
	case md.Op == apitype.OpRefresh || md.Op == apitype.OpRead || refresh:
		objDiff = oldOutputs.DiffWithOptions(newOutputs, filterDiffs...)
	default:
		objDiff = oldInputs.DiffWithOptions(newInputs, filterDiffs...)
	}

	return objDiff, dedupeSortedPaths(hiddenDiffs)
}

func dedupeSortedPaths(paths []resource.PropertyPath) []resource.PropertyPath {
	if len(paths) == 0 {
		return nil
	}
	slices.SortFunc(paths, func(a, b resource.PropertyPath) int {
		return cmp.Compare(a.String(), b.String())
	})
	return slices.CompactFunc(paths, func(a, b resource.PropertyPath) bool {
		return a.String() == b.String()
	})
}

func getProperty(key any, v resource.PropertyValue) (resource.PropertyValue, bool) {
	switch {
	case v.IsArray():
		index, ok := key.(int)
		arr := v.ArrayValue()
		if !ok || index < 0 || index >= len(arr) {
			return resource.NewNullProperty(), false
		}
		return arr[index], true
	case v.IsObject():
		k, ok := key.(string)
		if !ok {
			return resource.NewNullProperty(), false
		}
		val, exists := v.ObjectValue()[resource.PropertyKey(k)]
		if !exists {
			return resource.NewNullProperty(), false
		}
		return val, true
	case v.IsComputed() || v.IsSecret() || (v.IsOutput() && !v.OutputValue().Known):
		// Opaque values cannot be indexed statically; propagate the wrapper.
		return v, true
	case v.IsOutput() && v.OutputValue().Known:
		return getProperty(key, v.OutputValue().Element)
	default:
		return resource.NewNullProperty(), false
	}
}

func valueOrUnknown(v resource.PropertyValue, exists bool) resource.PropertyValue {
	if exists {
		return v
	}
	return UnknownPropertyValue()
}

func addDiff(
	fullPath, path resource.PropertyPath,
	kind apitype.DiffKind,
	parent *resource.ValueDiff,
	oldParent, newParent resource.PropertyValue,
	ignoreHidden resource.IgnorePathFunc,
	hiddenDiffs *[]resource.PropertyPath,
) {
	if len(path) == 0 {
		return
	}

	element := path[0]
	oldVal, hasOld := getProperty(element, oldParent)
	newVal, hasNew := getProperty(element, newParent)

	switch elem := element.(type) {
	case int:
		if parent.Array == nil {
			parent.Array = &resource.ArrayDiff{
				Adds:    make(map[int]resource.PropertyValue),
				Deletes: make(map[int]resource.PropertyValue),
				Sames:   make(map[int]resource.PropertyValue),
				Updates: make(map[int]resource.ValueDiff),
			}
		}
		addDiffEntry(parent.Array.Adds, parent.Array.Deletes, parent.Array.Updates, elem, fullPath, path, kind, oldVal, newVal, hasOld, hasNew, ignoreHidden, hiddenDiffs)
	case string:
		if parent.Object == nil {
			parent.Object = &resource.ObjectDiff{
				Adds:    make(resource.PropertyMap),
				Deletes: make(resource.PropertyMap),
				Sames:   make(resource.PropertyMap),
				Updates: make(map[resource.PropertyKey]resource.ValueDiff),
			}
		}
		addDiffEntry(parent.Object.Adds, parent.Object.Deletes, parent.Object.Updates, resource.PropertyKey(elem), fullPath, path, kind, oldVal, newVal, hasOld, hasNew, ignoreHidden, hiddenDiffs)
	}
}

func addDiffEntry[K comparable](
	adds, deletes map[K]resource.PropertyValue,
	updates map[K]resource.ValueDiff,
	key K,
	fullPath, path resource.PropertyPath,
	kind apitype.DiffKind,
	oldVal, newVal resource.PropertyValue,
	hasOld, hasNew bool,
	ignoreHidden resource.IgnorePathFunc,
	hiddenDiffs *[]resource.PropertyPath,
) {
	if len(path) == 1 {
		switch kind {
		case apitype.DiffAdd, apitype.DiffAddReplace:
			adds[key] = valueOrUnknown(newVal, hasNew)
		case apitype.DiffDelete, apitype.DiffDeleteReplace:
			deletes[key] = valueOrUnknown(oldVal, hasOld)
		default:
			var diffOpts []resource.DiffOption
			if ignoreHidden != nil {
				diffOpts = append(diffOpts, resource.InitialPropertyPath(slices.Clone(fullPath)), ignoreHidden)
			}
			prevHidden := len(*hiddenDiffs)
			if d := oldVal.DiffWithOptions(newVal, diffOpts...); d != nil {
				updates[key] = *d
			} else if ignoreHidden == nil || len(*hiddenDiffs) == prevHidden {
				updates[key] = resource.ValueDiff{Old: oldVal, New: newVal}
			}
		}
		return
	}

	switch {
	case oldVal.IsNull() && !newVal.IsNull():
		adds[key] = newVal
	case !oldVal.IsNull() && newVal.IsNull():
		deletes[key] = oldVal
	default:
		ed := updates[key]
		if ed.Old.IsNull() && hasOld {
			ed.Old = oldVal
		}
		if ed.New.IsNull() && hasNew {
			ed.New = newVal
		}
		addDiff(fullPath, path[1:], kind, &ed, oldVal, newVal, ignoreHidden, hiddenDiffs)
		updates[key] = ed
	}
}
