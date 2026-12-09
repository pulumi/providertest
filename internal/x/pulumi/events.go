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
	"maps"
	"slices"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/tokens"
)

// Step holds the translated user-facing diff and metadata extracted for a single
// resource or stack step from engine events.
type Step struct {
	URN             resource.URN
	Type            tokens.Type
	Name            string
	Op              apitype.OpType
	Diff            *resource.ObjectDiff
	DetailedDiff    map[string]apitype.PropertyDiff
	ReplaceKeys     []string
	HiddenDiffs     []resource.PropertyPath
	IsRefresh       bool
	DetailedReplace map[string]bool
}

func (s *Step) hasPropertyDiffs() bool {
	return s != nil && s.Diff != nil && s.Diff.AnyChanges()
}

// CollectSteps correlates ResourcePreEvent, ResOutputsEvent, and ResOpFailedEvent
// entries into translated deployment steps, refresh steps, and event-stream errors.
func CollectSteps(evts []events.EngineEvent) (steps, refreshSteps []*Step, errs []error) {
	stepIdxByURN := make(map[resource.URN]int)
	refreshIdxByURN := make(map[resource.URN]int)
	pendingRefresh := make(map[resource.URN]bool)

	for _, ev := range evts {
		if ev.Error != nil {
			errs = append(errs, ev.Error)
		}

		if ev.ResourcePreEvent != nil {
			md := ev.ResourcePreEvent.Metadata
			urn := resource.URN(md.URN)
			if md.Op == apitype.OpRefresh {
				pendingRefresh[urn] = true
				step := stepFromMetadata(md, true)
				if idx, exists := refreshIdxByURN[urn]; exists {
					refreshSteps[idx] = mergeStep(refreshSteps[idx], step)
				} else {
					refreshIdxByURN[urn] = len(refreshSteps)
					refreshSteps = append(refreshSteps, step)
				}
				continue
			}

			delete(pendingRefresh, urn)
			step := stepFromMetadata(md, false)
			if idx, exists := stepIdxByURN[step.URN]; exists {
				steps[idx] = mergeStep(steps[idx], step)
			} else {
				stepIdxByURN[step.URN] = len(steps)
				steps = append(steps, step)
			}
			continue
		}

		if ev.ResOutputsEvent != nil {
			md := ev.ResOutputsEvent.Metadata
			urn := resource.URN(md.URN)
			if pendingRefresh[urn] {
				delete(pendingRefresh, urn)
				step := stepFromMetadata(md, true)
				if step.Op == apitype.OpRefresh {
					switch {
					case md.Old != nil && md.New == nil:
						step.Op = apitype.OpDelete
					case step.hasPropertyDiffs():
						step.Op = apitype.OpUpdate
					default:
						step.Op = apitype.OpSame
					}
				}
				if idx, exists := refreshIdxByURN[urn]; exists {
					refreshSteps[idx] = step
				} else {
					refreshIdxByURN[urn] = len(refreshSteps)
					refreshSteps = append(refreshSteps, step)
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
						steps[idx].Diff = outDiff
						steps[idx].HiddenDiffs = hiddenDiffs
					}
				} else {
					step := stepFromMetadata(md, false)
					step.Diff = outDiff
					step.HiddenDiffs = hiddenDiffs
					stepIdxByURN[urn] = len(steps)
					steps = append(steps, step)
				}
				continue
			}

			if md.Op == apitype.OpImport || md.Op == apitype.OpImportReplacement || md.Op == apitype.OpRead {
				step := stepFromMetadata(md, md.Op == apitype.OpRead)
				if idx, exists := stepIdxByURN[urn]; exists {
					steps[idx] = step
				} else {
					stepIdxByURN[urn] = len(steps)
					steps = append(steps, step)
				}
			}
			continue
		}

		if ev.ResOpFailedEvent != nil {
			delete(pendingRefresh, resource.URN(ev.ResOpFailedEvent.Metadata.URN))
		}
	}

	return steps, refreshSteps, errs
}

func stepFromMetadata(md apitype.StepEventMetadata, isRefresh bool) *Step {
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
				detailedReplace[CanonicalPropertyPath(rawPath)] = IsReplaceDiffKind(pd.Kind)
			}
		}
	}

	return &Step{
		URN:             urn,
		Type:            typ,
		Name:            name,
		Op:              md.Op,
		Diff:            objDiff,
		DetailedDiff:    detailedDiff,
		ReplaceKeys:     replaceKeys,
		HiddenDiffs:     hiddenDiffs,
		IsRefresh:       isRefresh,
		DetailedReplace: detailedReplace,
	}
}

// CanonicalPropertyPath returns the normalized string form of raw according to
// Pulumi's PropertyPath syntax, falling back to raw if parsing fails.
func CanonicalPropertyPath(raw string) string {
	elems, err := resource.ParsePropertyPath(raw)
	if err != nil {
		return raw
	}
	return elems.String()
}

// IsReplaceDiffKind reports whether k forces resource replacement.
func IsReplaceDiffKind(k apitype.DiffKind) bool {
	return k == apitype.DiffAddReplace ||
		k == apitype.DiffDeleteReplace ||
		k == apitype.DiffUpdateReplace
}

func collectReplaceKeys(md apitype.StepEventMetadata) []string {
	var keys []string
	for _, k := range md.Keys {
		if k != "" {
			keys = append(keys, resource.PropertyPath{k}.String())
		}
	}
	for path, pd := range md.DetailedDiff {
		if path != "" && IsReplaceDiffKind(pd.Kind) {
			keys = append(keys, CanonicalPropertyPath(path))
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func isReplaceSubOp(op apitype.OpType) bool {
	return op == apitype.OpCreateReplacement ||
		op == apitype.OpDeleteReplaced ||
		op == apitype.OpDiscardReplaced
}

func mergeStep(existing, next *Step) *Step {
	// Consolidate OpReplace with its paired OpCreateReplacement / OpDeleteReplaced / OpDiscardReplaced sub-steps.
	if existing.Op == apitype.OpReplace && isReplaceSubOp(next.Op) {
		backfillReplaceKeys(existing, next)
		return existing
	}
	if isReplaceSubOp(existing.Op) && next.Op == apitype.OpReplace {
		backfillReplaceKeys(next, existing)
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

func backfillReplaceKeys(target, source *Step) {
	if len(source.ReplaceKeys) == 0 {
		return
	}
	target.ReplaceKeys = append(target.ReplaceKeys, source.ReplaceKeys...)
	slices.Sort(target.ReplaceKeys)
	target.ReplaceKeys = slices.Compact(target.ReplaceKeys)
}
