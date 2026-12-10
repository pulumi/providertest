package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pulumi/providertest/providers"
	"github.com/pulumi/providertest/pulumitest"
	"github.com/pulumi/providertest/pulumitest/assertrefresh"
	"github.com/pulumi/providertest/pulumitest/opttest"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	"gopkg.in/yaml.v3"
)

type ProviderResourceConformance struct {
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

func NewResourceConformanceTest(program []byte, name string, provider Provider) *ProviderResourceConformance {
	return &ProviderResourceConformance{
		resourceName: name,
		program:      program,
		provider:     provider,
	}
}

func (c *ProviderResourceConformance) AssertCreate(t *testing.T) {
	fmt.Println("This resource creates.")

	// Make the test
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), c.program, 0o600); err != nil {
		t.Fatal(err)
	}
	pt := pulumitest.NewPulumiTest(t, dir, c.provider.option)

	// create resource
	pt.Up(t)

	// get resource properties from program
	var program struct {
		Resources map[string]struct {
			Properties map[string]any `yaml:"properties"`
		} `yaml:"resources"`
	}
	programString := pt.ReadPulumiYaml(t)

	err := yaml.Unmarshal([]byte(programString), &program)

	if err != nil {
		t.Fatalf("could not parse Pulumi.yaml: %v", err)
	}

	programResource, ok := program.Resources[c.resourceName]
	if !ok {
		t.Fatalf("Pulumi.yaml has no resource named %s", c.resourceName)
	}
	programProperties := resource.NewPropertyMapFromMap(programResource.Properties)

	// get state from stack export

	var deployment apitype.DeploymentV3
	state := pt.ExportStack(t)
	err = json.Unmarshal(state.Deployment, &deployment)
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

	stateOutputs := resource.NewPropertyMapFromMap(stateResource.Outputs)

	// pulumi preview diff assertions are probably better than low-level diff. Use engine structured pulumi preview diff to assert over specifics.

	// Compare program Properties with state Outputs to show that program Properties landed in state
	diff := programProperties.Diff(stateOutputs)
	for path, change := range plugin.NewDetailedDiffFromObjectDiff(diff, false) {
		propertyPath, err := resource.ParsePropertyPath(path)
		if err != nil {
			t.Fatalf("could not parse path %s: %v", path, err)
		}

		programValue, _ := propertyPath.Get(resource.NewObjectProperty(programProperties))
		outputValue, _ := propertyPath.Get(resource.NewObjectProperty(stateOutputs))

		switch change.Kind {
		case plugin.DiffDelete:
			t.Errorf("program set %s to %v, but %s does not exist in state after pulumi up", path, programValue, path)
		case plugin.DiffUpdate:
			//This could be the API reformatting the value, so we log
			t.Logf("program set %s to %v, but in the state, %s has value %v instead", path, programValue, path, outputValue)
		}
	}

	// A Read should show no changes. There's a helper for this already.
	refresh := pt.Refresh(t)
	assertrefresh.HasNoChanges(t, refresh)

}

func (c *ProviderResourceConformance) AssertDiff(t *testing.T) {
	fmt.Println("This resource diffs.")
}
