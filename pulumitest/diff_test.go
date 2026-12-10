package pulumitest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pulumi/providertest/pulumitest"
	"github.com/pulumi/providertest/pulumitest/assertdiff"
	"github.com/pulumi/providertest/pulumitest/plandiff"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optpreview"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func passwordProgramYAML(length int) []byte {
	return []byte(fmt.Sprintf(`name: yaml_program
runtime: yaml
description: A minimal Random Pulumi YAML program.
outputs:
  name: ${username.id}
resources:
  username:
    type: random:RandomPet
    options:
      version: 4.18.4
  password:
    type: random:RandomPassword
    options:
      version: 4.18.4
    properties:
      length: %d
`, length))
}

func TestLastDiff(t *testing.T) {
	t.Parallel()

	pt := pulumitest.NewPulumiTest(t, filepath.Join("testdata", "yaml_program"))
	assert.Nil(t, pt.LastDiff())

	// Initial preview should show creation of username.
	pt.Preview(t)
	initialPreviewDiff := pt.LastDiff()
	require.NotNil(t, initialPreviewDiff)
	assert.Equal(t, plandiff.OpPreview, initialPreviewDiff.Operation)
	assertdiff.ResourceOp(t, initialPreviewDiff, "username", apitype.OpCreate)

	// Deploy and verify saved initialPreviewDiff remains untouched while LastDiff updates to Up.
	pt.Up(t)
	upDiff := pt.LastDiff()
	require.NotNil(t, upDiff)
	assert.Equal(t, plandiff.OpUp, upDiff.Operation)
	assert.Equal(t, plandiff.OpPreview, initialPreviewDiff.Operation)

	// Subsequent preview and refresh should show zero user-facing changes.
	pt.Preview(t, optpreview.Diff())
	assertdiff.HasNoChanges(t, pt.LastDiff())
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), "username")

	pt.Refresh(t)
	assertdiff.HasNoChanges(t, pt.LastDiff())
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), "username")

	// Adding a second resource creates only that resource and keeps username unchanged.
	require.NoError(t, os.WriteFile(filepath.Join(pt.WorkingDir(), "Pulumi.yaml"), passwordProgramYAML(10), 0o600))
	pt.Preview(t, optpreview.Diff())
	addDiff := pt.LastDiff()
	assertdiff.HasNoDeletes(t, addDiff)
	assertdiff.HasNoReplacements(t, addDiff)
	assertdiff.ResourceUnchanged(t, addDiff, "username")
	assertdiff.ResourceOp(t, addDiff, "password", apitype.OpCreate)
	assertdiff.HasExactPropertyDiffs(t, addDiff, "password", plandiff.Expect{
		Adds: map[string]any{
			"length": 10,
		},
	})

	pt.Up(t)

	// Updating password.length produces an exact property update diff.
	require.NoError(t, os.WriteFile(filepath.Join(pt.WorkingDir(), "Pulumi.yaml"), passwordProgramYAML(16), 0o600))
	pt.Preview(t, optpreview.Diff())
	updateDiff := pt.LastDiff()
	assertdiff.ResourceUnchanged(t, updateDiff, "username")
	assertdiff.HasPropertyUpdate(t, updateDiff, "password", "length", 10, 16)
	assertdiff.HasExactPropertyDiffs(t, updateDiff, "password", plandiff.Expect{
		Updates: map[string]plandiff.Change{
			"length": {Old: 10, New: 16},
		},
	})
}
