package conformance

// Note: This file is an example of how one would run the conformance test in conformance/conformance.go.

import (
	"testing"
)

const configMapProgram = `name: conformance
runtime: yaml
resources:
  my-config-map:
    type: kubernetes:core/v1:ConfigMap
    properties:
      data:
        color:
          fn::secret: blue
`

func TestConfigMapConformance(t *testing.T) {

	conformance := NewResourceTest([]byte(configMapProgram), "my-config-map", ProviderPlugin("kubernetes", "4.34.3"))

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

	conformance := NewResourceTest([]byte(randomStringProgram), "my-string", ProviderPlugin("random", "4.21.1"))

	t.Run("Basic Create works", func(t *testing.T) {
		conformance.AssertCreate(t)
	})
}
