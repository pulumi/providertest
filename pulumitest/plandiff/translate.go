package plandiff

import (
	"cmp"
	"slices"
	"sort"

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
		oldInputs = decodePropertyMap(md.Old.Inputs)
		oldOutputs = decodePropertyMap(md.Old.Outputs)
	}
	if md.New != nil {
		newInputs = decodePropertyMap(md.New.Inputs)
		newOutputs = decodePropertyMap(md.New.Outputs)
	}

	var hiddenPaths []resource.PropertyPath
	if md.New != nil && len(md.New.HideDiffs) > 0 {
		hiddenPaths = md.New.HideDiffs
	} else if md.Old != nil && len(md.Old.HideDiffs) > 0 {
		hiddenPaths = md.Old.HideDiffs
	}

	var hiddenDiffs []resource.PropertyPath

	if md.DetailedDiff != nil {
		if len(md.DetailedDiff) == 0 {
			return nil, nil
		}

		paths := make([]string, 0, len(md.DetailedDiff))
		for p := range md.DetailedDiff {
			paths = append(paths, p)
		}
		sort.Strings(paths)

		var rootDiff resource.ValueDiff
		for _, rawPath := range paths {
			pdiff := md.DetailedDiff[rawPath]
			elements, err := resource.ParsePropertyPath(rawPath)
			if err != nil {
				elements = resource.PropertyPath{rawPath}
			}

			hidden := false
			for _, hp := range hiddenPaths {
				if hp.Contains(elements) {
					hiddenDiffs = append(hiddenDiffs, hp)
					hidden = true
					break
				}
			}
			if hidden {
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

			addDiff(elements, pdiff.Kind, &rootDiff, olds, news)
		}

		return rootDiff.Object, dedupeSortedPaths(hiddenDiffs)
	}

	var diffOpts []resource.DiffOption
	if len(hiddenPaths) > 0 {
		ignoreFn := resource.IgnorePathFunc(func(p resource.PropertyPath) bool {
			for _, hp := range hiddenPaths {
				if hp.Contains(p) {
					hiddenDiffs = append(hiddenDiffs, hp)
					return true
				}
			}
			return false
		})
		diffOpts = append(diffOpts, ignoreFn)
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
	case md.Op == apitype.OpRefresh || refresh:
		objDiff = oldOutputs.DiffWithOptions(newOutputs, diffOpts...)
	default:
		objDiff = oldInputs.DiffWithOptions(newInputs, diffOpts...)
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
	return unknownPropertyValue()
}

func ensureObjectDiff(parent *resource.ValueDiff) {
	if parent.Object == nil {
		parent.Object = &resource.ObjectDiff{
			Adds:    make(resource.PropertyMap),
			Deletes: make(resource.PropertyMap),
			Sames:   make(resource.PropertyMap),
			Updates: make(map[resource.PropertyKey]resource.ValueDiff),
		}
	}
}

func ensureArrayDiff(parent *resource.ValueDiff) {
	if parent.Array == nil {
		parent.Array = &resource.ArrayDiff{
			Adds:    make(map[int]resource.PropertyValue),
			Deletes: make(map[int]resource.PropertyValue),
			Sames:   make(map[int]resource.PropertyValue),
			Updates: make(map[int]resource.ValueDiff),
		}
	}
}

func addDiff(
	path resource.PropertyPath,
	kind apitype.DiffKind,
	parent *resource.ValueDiff,
	oldParent, newParent resource.PropertyValue,
) {
	if len(path) == 0 {
		return
	}

	element := path[0]
	oldVal, hasOld := getProperty(element, oldParent)
	newVal, hasNew := getProperty(element, newParent)

	switch elem := element.(type) {
	case int:
		ensureArrayDiff(parent)
		if len(path) == 1 {
			switch kind {
			case apitype.DiffAdd, apitype.DiffAddReplace:
				parent.Array.Adds[elem] = valueOrUnknown(newVal, hasNew)
			case apitype.DiffDelete, apitype.DiffDeleteReplace:
				parent.Array.Deletes[elem] = valueOrUnknown(oldVal, hasOld)
			default:
				vd := resource.ValueDiff{Old: oldVal, New: newVal}
				if d := oldVal.Diff(newVal); d != nil {
					vd = *d
				}
				parent.Array.Updates[elem] = vd
			}
			return
		}

		switch {
		case oldVal.IsNull() && !newVal.IsNull():
			parent.Array.Adds[elem] = newVal
		case !oldVal.IsNull() && newVal.IsNull():
			parent.Array.Deletes[elem] = oldVal
		default:
			ed := parent.Array.Updates[elem]
			if ed.Old.IsNull() && hasOld {
				ed.Old = oldVal
			}
			if ed.New.IsNull() && hasNew {
				ed.New = newVal
			}
			addDiff(path[1:], kind, &ed, oldVal, newVal)
			parent.Array.Updates[elem] = ed
		}

	case string:
		ensureObjectDiff(parent)
		key := resource.PropertyKey(elem)
		if len(path) == 1 {
			switch kind {
			case apitype.DiffAdd, apitype.DiffAddReplace:
				parent.Object.Adds[key] = valueOrUnknown(newVal, hasNew)
			case apitype.DiffDelete, apitype.DiffDeleteReplace:
				parent.Object.Deletes[key] = valueOrUnknown(oldVal, hasOld)
			default:
				vd := resource.ValueDiff{Old: oldVal, New: newVal}
				if d := oldVal.Diff(newVal); d != nil {
					vd = *d
				}
				parent.Object.Updates[key] = vd
			}
			return
		}

		switch {
		case oldVal.IsNull() && !newVal.IsNull():
			parent.Object.Adds[key] = newVal
		case !oldVal.IsNull() && newVal.IsNull():
			parent.Object.Deletes[key] = oldVal
		default:
			ed := parent.Object.Updates[key]
			if ed.Old.IsNull() && hasOld {
				ed.Old = oldVal
			}
			if ed.New.IsNull() && hasNew {
				ed.New = newVal
			}
			addDiff(path[1:], kind, &ed, oldVal, newVal)
			parent.Object.Updates[key] = ed
		}
	}
}
