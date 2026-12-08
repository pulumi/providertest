package assertdiff

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/pulumi/providertest/pulumitest/plandiff"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
)

// TestingT is the subset of *testing.T used by assertdiff.
type TestingT interface {
	Helper()
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

var (
	deleteOps = []apitype.OpType{
		apitype.OpDelete,
		apitype.OpDeleteReplaced,
		apitype.OpReplace,
	}
	replaceOps = []apitype.OpType{
		apitype.OpReplace,
		apitype.OpCreateReplacement,
		apitype.OpDeleteReplaced,
		apitype.OpDiscardReplaced,
		apitype.OpImportReplacement,
		apitype.OpReadReplacement,
	}
)

func requireDiff(t TestingT, diff *plandiff.PlanDiff) {
	t.Helper()
	if diff == nil {
		t.Fatalf("no diff recorded (did you run Preview, Up, Refresh, or Destroy first?)")
	}
}

func requireResource(t TestingT, diff *plandiff.PlanDiff, nameOrURN string) *plandiff.ResourceDiff {
	t.Helper()
	requireDiff(t, diff)
	r, err := diff.Resource(nameOrURN)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return r
}

// HasNoChanges asserts that no resource (including providers and refresh steps) has any operation or property diff.
func HasNoChanges(t TestingT, diff *plandiff.PlanDiff) {
	t.Helper()
	requireDiff(t, diff)

	var changed []*plandiff.ResourceDiff
	for _, r := range diff.AllResources() {
		if r.HasChanges() || r.HasPropertyDiffs() {
			changed = append(changed, r)
		}
	}
	if diff.Operation != plandiff.OpRefresh || len(diff.Steps) > 0 {
		for _, r := range diff.RefreshSteps {
			if r.HasChanges() || r.HasPropertyDiffs() {
				changed = append(changed, r)
			}
		}
	}

	if len(changed) > 0 {
		t.Errorf("expected no changes in %s diff:\n%s", diff.Operation, diff.String())
	}
}

// HasNoDeletes asserts that no resource in the diff is deleted or replaced.
func HasNoDeletes(t TestingT, diff *plandiff.PlanDiff) {
	t.Helper()
	requireDiff(t, diff)

	var deleted []*plandiff.ResourceDiff
	for _, r := range diff.AllResources() {
		if slices.Contains(deleteOps, r.Op) {
			deleted = append(deleted, r)
		}
	}
	if len(deleted) > 0 {
		t.Errorf("expected no deletes in %s diff:\n%s", diff.Operation, diff.String())
	}
}

// HasNoReplacements asserts that no resource in the diff is replaced.
func HasNoReplacements(t TestingT, diff *plandiff.PlanDiff) {
	t.Helper()
	requireDiff(t, diff)

	var replaced []*plandiff.ResourceDiff
	for _, r := range diff.AllResources() {
		if slices.Contains(replaceOps, r.Op) {
			replaced = append(replaced, r)
		}
	}
	if len(replaced) > 0 {
		t.Errorf("expected no replacements in %s diff:\n%s", diff.Operation, diff.String())
	}
}

// ResourceUnchanged asserts that the named resource (or URN) has OpSame and no property diffs.
func ResourceUnchanged(t TestingT, diff *plandiff.PlanDiff, nameOrURN string) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)
	if r.HasChanges() || r.HasPropertyDiffs() {
		t.Errorf("expected resource %q to be unchanged in %s diff, got:\n%s", nameOrURN, diff.Operation, r.String())
	}
}

// ResourceOp asserts that the named resource (or URN) has the expected operation type.
func ResourceOp(t TestingT, diff *plandiff.PlanDiff, nameOrURN string, wantOp apitype.OpType) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)
	if r.Op != wantOp {
		t.Errorf("expected resource %q to have op %q in %s diff, got %q:\n%s", nameOrURN, wantOp, diff.Operation, r.Op, r.String())
	}
}

// PropertyUnchanged asserts that the property at path has no diff on the named resource.
func PropertyUnchanged(t TestingT, diff *plandiff.PlanDiff, nameOrURN, path string) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)
	if c, found := r.LookupProperty(path); found {
		t.Errorf("expected property %q on resource %q to be unchanged, got %s diff (%s -> %s):\n%s",
			path, nameOrURN, c.Kind, plandiff.FormatValue(c.Old), plandiff.FormatValue(c.New), r.String())
	}
}

// HasPropertyAdd asserts that the property at path was added with a value matching wantNew.
func HasPropertyAdd(t TestingT, diff *plandiff.PlanDiff, nameOrURN, path string, wantNew any) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)
	c, found := r.LookupProperty(path)
	if !found {
		t.Errorf("expected property %q to be added on resource %q, but no diff was found:\n%s", path, nameOrURN, r.String())
		return
	}
	if c.Kind != plandiff.ChangeAdd {
		t.Errorf("expected property %q on resource %q to be added, got %s:\n%s", path, nameOrURN, c.Kind, r.String())
		return
	}
	if !plandiff.MatchesValue(c.New, wantNew) {
		t.Errorf("property %q add on resource %q: expected %s, got %s:\n%s",
			path, nameOrURN, plandiff.FormatExpected(wantNew), plandiff.FormatValue(c.New), r.String())
	}
}

// HasPropertyDelete asserts that the property at path was deleted with an old value matching wantOld.
func HasPropertyDelete(t TestingT, diff *plandiff.PlanDiff, nameOrURN, path string, wantOld any) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)
	c, found := r.LookupProperty(path)
	if !found {
		t.Errorf("expected property %q to be deleted on resource %q, but no diff was found:\n%s", path, nameOrURN, r.String())
		return
	}
	if c.Kind != plandiff.ChangeDelete {
		t.Errorf("expected property %q on resource %q to be deleted, got %s:\n%s", path, nameOrURN, c.Kind, r.String())
		return
	}
	if !plandiff.MatchesValue(c.Old, wantOld) {
		t.Errorf("property %q delete on resource %q: expected old value %s, got %s:\n%s",
			path, nameOrURN, plandiff.FormatExpected(wantOld), plandiff.FormatValue(c.Old), r.String())
	}
}

// HasPropertyUpdate asserts that the property at path was updated from wantOld to wantNew.
func HasPropertyUpdate(t TestingT, diff *plandiff.PlanDiff, nameOrURN, path string, wantOld, wantNew any) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)
	c, found := r.LookupProperty(path)
	if !found {
		t.Errorf("expected property %q to be updated on resource %q, but no diff was found:\n%s", path, nameOrURN, r.String())
		return
	}
	if c.Kind != plandiff.ChangeUpdate {
		t.Errorf("expected property %q on resource %q to be updated, got %s:\n%s", path, nameOrURN, c.Kind, r.String())
		return
	}
	if !plandiff.MatchesValue(c.Old, wantOld) {
		t.Errorf("property %q update old value on resource %q: expected %s, got %s:\n%s",
			path, nameOrURN, plandiff.FormatExpected(wantOld), plandiff.FormatValue(c.Old), r.String())
	}
	if !plandiff.MatchesValue(c.New, wantNew) {
		t.Errorf("property %q update new value on resource %q: expected %s, got %s:\n%s",
			path, nameOrURN, plandiff.FormatExpected(wantNew), plandiff.FormatValue(c.New), r.String())
	}
}

// HasExactPropertyDiffs asserts that the resource's leaf property diffs match want exactly
// (no missing diffs and no unexpected extra diffs).
func HasExactPropertyDiffs(t TestingT, diff *plandiff.PlanDiff, nameOrURN string, want plandiff.Expect) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)

	type expectedEntry struct {
		kind plandiff.PropertyChangeKind
		old  any
		new  any
	}
	expected := make(map[string]expectedEntry, len(want.Adds)+len(want.Deletes)+len(want.Updates))
	for rawPath, newVal := range want.Adds {
		expected[canonicalPath(rawPath)] = expectedEntry{kind: plandiff.ChangeAdd, new: newVal}
	}
	for rawPath, oldVal := range want.Deletes {
		p := canonicalPath(rawPath)
		if _, exists := expected[p]; exists {
			t.Fatalf("duplicate path %q in expected property diffs", rawPath)
		}
		expected[p] = expectedEntry{kind: plandiff.ChangeDelete, old: oldVal}
	}
	for rawPath, ch := range want.Updates {
		p := canonicalPath(rawPath)
		if _, exists := expected[p]; exists {
			t.Fatalf("duplicate path %q in expected property diffs", rawPath)
		}
		expected[p] = expectedEntry{kind: plandiff.ChangeUpdate, old: ch.Old, new: ch.New}
	}

	actualList := r.PropertyDiffs()
	actualByPath := make(map[string]plandiff.PropertyChange, len(actualList))
	for _, c := range actualList {
		actualByPath[c.Path] = c
	}

	var problems []string

	expectedPaths := make([]string, 0, len(expected))
	for p := range expected {
		expectedPaths = append(expectedPaths, p)
	}
	sort.Strings(expectedPaths)

	for _, p := range expectedPaths {
		exp := expected[p]
		act, ok := actualByPath[p]
		if !ok {
			problems = append(problems, fmt.Sprintf("missing %s on %q", exp.kind, p))
			continue
		}
		if act.Kind != exp.kind {
			problems = append(problems, fmt.Sprintf("path %q: expected %s, got %s", p, exp.kind, act.Kind))
			continue
		}
		switch exp.kind {
		case plandiff.ChangeAdd:
			if !plandiff.MatchesValue(act.New, exp.new) {
				problems = append(problems, fmt.Sprintf("add %q: expected %s, got %s",
					p, plandiff.FormatExpected(exp.new), plandiff.FormatValue(act.New)))
			}
		case plandiff.ChangeDelete:
			if !plandiff.MatchesValue(act.Old, exp.old) {
				problems = append(problems, fmt.Sprintf("delete %q: expected %s, got %s",
					p, plandiff.FormatExpected(exp.old), plandiff.FormatValue(act.Old)))
			}
		case plandiff.ChangeUpdate:
			if !plandiff.MatchesValue(act.Old, exp.old) {
				problems = append(problems, fmt.Sprintf("update %q old: expected %s, got %s",
					p, plandiff.FormatExpected(exp.old), plandiff.FormatValue(act.Old)))
			}
			if !plandiff.MatchesValue(act.New, exp.new) {
				problems = append(problems, fmt.Sprintf("update %q new: expected %s, got %s",
					p, plandiff.FormatExpected(exp.new), plandiff.FormatValue(act.New)))
			}
		}
	}

	for _, act := range actualList {
		if _, ok := expected[act.Path]; !ok {
			switch act.Kind {
			case plandiff.ChangeAdd:
				problems = append(problems, fmt.Sprintf("unexpected add %q: %s", act.Path, plandiff.FormatValue(act.New)))
			case plandiff.ChangeDelete:
				problems = append(problems, fmt.Sprintf("unexpected delete %q: %s", act.Path, plandiff.FormatValue(act.Old)))
			case plandiff.ChangeUpdate:
				problems = append(problems, fmt.Sprintf("unexpected update %q: %s -> %s",
					act.Path, plandiff.FormatValue(act.Old), plandiff.FormatValue(act.New)))
			}
		}
	}

	if len(problems) > 0 {
		t.Errorf("property diffs on resource %q did not match expectation:\n  - %s\nactual diff:\n%s",
			nameOrURN, strings.Join(problems, "\n  - "), r.String())
	}
}

// HasReplaceKeys asserts that the named resource is being replaced and that ReplaceKeys contains every key in wantKeys.
func HasReplaceKeys(t TestingT, diff *plandiff.PlanDiff, nameOrURN string, wantKeys ...string) {
	t.Helper()
	r := requireResource(t, diff, nameOrURN)
	if !slices.Contains(replaceOps, r.Op) {
		t.Errorf("expected resource %q to be replaced in %s diff, got op %q:\n%s",
			nameOrURN, diff.Operation, r.Op, r.String())
		return
	}
	var missing []string
	for _, k := range wantKeys {
		if !slices.Contains(r.ReplaceKeys, k) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		t.Errorf("expected replace keys %v on resource %q, missing %v (got %v):\n%s",
			wantKeys, nameOrURN, missing, r.ReplaceKeys, r.String())
	}
}

func canonicalPath(raw string) string {
	elems, err := resource.ParsePropertyPath(raw)
	if err != nil {
		return raw
	}
	return elems.String()
}
