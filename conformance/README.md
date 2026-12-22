# conformance

Experimental. Not intended for use at this time.

## Purpose

This is a set of provider resource behavior conformance tests aimed at aiding in writing a native Pulumi provider. 
It is an opinionated abstraction of the more flexible `pulumitest` library, designed to cover [provider resource lifecycle scenarios.](https://app.notion.com/p/429fdbdf1cce81fdb739f03beca1761d)

Scope: resource behavior only. The provider/engine contract is not tested here.

## How it works

- The provider author provides a YAML program, the resource's name, and the provider.
- Each Assert method creates its own temporary stack, runs Pulumi operations through the engine, and checks the results.
- Each Assert runs independently.

## Choosing a provider

- `ProviderPlugin(name, version)`: a released plugin, downloaded.
- `ProviderBinary(name, path)`: a binary you built.
- `ProviderServer(name, factory)`: your provider running inside the test process.

## Assertions

### AssertCreate

- Operations it runs: `pulumi up`, then `pulumi preview`, then `pulumi refresh`.
- What it checks:
  - `pulumi up` succeeds.
  - If an input is set, and the schema lists it in `required`, it exists in the outputs.
  - Each secret input stays secret in the outputs.
  - `pulumi preview` shows no changes.
  - `pulumi refresh` shows no changes.
- If the preview or refresh check fails, the error shows the detailed diff.

### AssertUpdate

This assertion needs an additional program that differs from the test's input program.

- `changedProgram` is the same program with one or more changed inputs.
- Operations it runs: `pulumi up`, `pulumi refresh`, and `pulumi preview` of the program. Then, with the changed program: `pulumi preview`, `pulumi refresh`, `pulumi up`, `pulumi preview`, and `pulumi refresh`.
- What it checks:
  - After the refresh, the preview of the program shows no changes.
  - The preview of the changed program shows a change to the resource.
  - The refresh after the preview of the changed program shows no changes, because a preview must not change anything.
  - `pulumi up` of the changed program succeeds.
  - If an input is set, and the schema lists it in `required`, it exists in the outputs.
  - Each secret input stays secret in the outputs.
  - After the update, `pulumi preview` shows no changes.
  - After the update, `pulumi refresh` shows no changes.
- If a refresh check fails, the error shows the detailed diff.

## Example

### Random (no outside services needed)

```go
package provider

import (
	"testing"

	"github.com/pulumi/providertest/conformance"
)

const randomStringProgram = `name: conformance
runtime: yaml
resources:
  my-string:
    type: random:index:RandomString
    properties:
      length: 16
`

func TestRandomStringConformance(t *testing.T) {
	c := conformance.NewResourceTest([]byte(randomStringProgram), "my-string",
		conformance.ProviderPlugin("random", "4.21.1"))

	t.Run("Create", c.AssertCreate)
	t.Run("Delete", c.AssertDelete)
}
```

### Kubernetes ConfigMap (needs a Kubernetes cluster)

```go
package provider

import (
	"testing"

	"github.com/pulumi/providertest/conformance"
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

const changedConfigMapProgram = `name: conformance
runtime: yaml
resources:
  my-config-map:
    type: kubernetes:core/v1:ConfigMap
    properties:
      data:
        color:
          fn::secret: green
`

func TestConfigMapConformance(t *testing.T) {
	c := conformance.NewResourceTest([]byte(configMapProgram), "my-config-map",
		conformance.ProviderPlugin("kubernetes", "4.34.3"))

	t.Run("Create", c.AssertCreate)
	t.Run("Update", c.AssertUpdate([]byte(changedConfigMapProgram)))
	t.Run("Delete", c.AssertDelete)
}
```
