package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pulumi/providertest/internal/x/pulumi"
	"github.com/pulumi/providertest/providers"
	"github.com/pulumi/providertest/pulumitest"
	"github.com/pulumi/providertest/pulumitest/assertdiff"
	"github.com/pulumi/providertest/pulumitest/opttest"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
)

type ResourceTest struct {
	program      []byte
	resourceName string
	provider     Provider
}

// Abstraction of the Provider opttest.Options.
type Provider struct {
	option opttest.Option
}

func ProviderPlugin(name, version string) Provider {
	return Provider{option: opttest.AttachDownloadedPlugin(name, version)}
}

func ProviderBinary(name, path string) Provider {
	return Provider{option: opttest.AttachProviderBinary(name, path)}
}

func ProviderServer(name string, factory providers.ResourceProviderServerFactory) Provider {
	return Provider{option: opttest.AttachProviderServer(name, factory)}
}

func NewResourceTest(program []byte, name string, provider Provider) *ResourceTest {
	if provider.option == nil {
		panic("conformance: no provider: create it with ProviderPlugin, ProviderBinary, or ProviderServer")
	}
	return &ResourceTest{
		resourceName: name,
		program:      program,
		provider:     provider,
	}
}

func (c *ResourceTest) AssertCreate(t *testing.T) {
	fmt.Println("This resource creates.")

	// Make the test
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), c.program, 0o600); err != nil {
		t.Fatal(err)
	}
	pt := pulumitest.NewPulumiTest(t, dir, c.provider.option)

	// create resource
	pt.Up(t)

	// get state from stack export
	var deployment apitype.DeploymentV3
	state := pt.ExportStack(t)
	err := json.Unmarshal(state.Deployment, &deployment)
	if err != nil {
		t.Fatalf("could not unmarshal state: %v", err)
	}
	var stateResource *apitype.ResourceV3
	for i, res := range deployment.Resources {
		if res.URN.Name() == c.resourceName {
			stateResource = &deployment.Resources[i]
			break
		}
	}
	if stateResource == nil {
		t.Fatalf("state file shows no resource named %s", c.resourceName)
	}

	stateInputs := pulumi.DecodePropertyMap(stateResource.Inputs)
	stateOutputs := pulumi.DecodePropertyMap(stateResource.Outputs)

	// Compare Inputs with Outputs to catch missing fields and leaked secrets
	diff := stateInputs.Diff(stateOutputs)
	for path, change := range plugin.NewDetailedDiffFromObjectDiff(diff, false) {
		propertyPath, err := resource.ParsePropertyPath(path)
		if err != nil {
			t.Fatalf("could not parse path %s: %v", path, err)
		}
		inputValue, _ := propertyPath.Get(resource.NewObjectProperty(stateInputs))
		outputValue, _ := propertyPath.Get(resource.NewObjectProperty(stateOutputs))

		switch change.Kind {
		case plugin.DiffDelete:
			t.Errorf("inputs set %s to %v, but %s does not exist in outputs after pulumi up", path, inputValue, path)

		case plugin.DiffUpdate:
			if inputValue.IsSecret() && !outputValue.IsSecret() {
				t.Errorf("input %s is secret, but output %s is not secret", path, path)
			}
		}
	}

	// A preview should show no changes. LastDiff displays detailed changes.
	pt.Preview(t)
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), c.resourceName)

	// A Read should show no changes.
	pt.Refresh(t)
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), c.resourceName)
}

func (c *ResourceTest) AssertDiff(t *testing.T) {
	fmt.Println("This resource diffs.")
}
