package conformance

// Note: This file is an example of how one would run the conformance test in conformance/conformance.go.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pulumi/providertest/pulumitest"
	"github.com/pulumi/providertest/pulumitest/opttest"
)

const configMapProgram = `name: conformance
runtime: yaml
resources:
  my-config-map:
    type: kubernetes:core/v1:ConfigMap
    properties:
      data:
        color: blue
`

func TestConfigMapConformance(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), []byte(configMapProgram), 0o600); err != nil {
		t.Fatal(err)
	}

	pt := pulumitest.NewPulumiTest(t, dir,
		opttest.AttachDownloadedPlugin("kubernetes", "4.34.3"),
	)

	conformance := NewResourceConformanceTest(pt, "my-config-map")

	t.Run("Basic Create works", func(t *testing.T) {
		conformance.AssertCreate(t)
	})
	t.Run("diffshows changes", func(t *testing.T) {
		conformance.AssertDiff(t)
	})
}

const randomStringProgram = `name: conformance
runtime: yaml
resources:
  my-string:
    type: random:index:RandomString
    properties:
      length: 16
`

func TestRandomStringConformance(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), []byte(randomStringProgram), 0o600); err != nil {
		t.Fatal(err)
	}

	pt := pulumitest.NewPulumiTest(t, dir,
		opttest.AttachDownloadedPlugin("random", "4.21.1"),
	)

	conformance := NewResourceConformanceTest(pt, "my-string")

	t.Run("Basic Create works", func(t *testing.T) {
		conformance.AssertCreate(t)
	})
}
