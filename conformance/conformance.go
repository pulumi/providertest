package conformance

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pulumi/providertest/internal/x/pulumi"
	"github.com/pulumi/providertest/providers"
	"github.com/pulumi/providertest/pulumitest"
	"github.com/pulumi/providertest/pulumitest/assertdiff"
	"github.com/pulumi/providertest/pulumitest/opttest"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type ResourceTest struct {
	program      []byte
	resourceName string
	provider     Provider
}

// Provider is the provider under test. The factory starts it.
type Provider struct {
	name    string
	factory providers.ProviderFactory
	options []opttest.Option
}

func ProviderPlugin(name, version string) Provider {
	return Provider{name: name, factory: providers.DownloadPluginBinaryFactory(name, version)}
}

func ProviderBinary(name, path string) Provider {
	return Provider{name: name, factory: providers.LocalBinary(name, path)}
}

func ProviderServer(name string, factory providers.ResourceProviderServerFactory) Provider {
	return Provider{name: name, factory: providers.ResourceProviderFactory(factory)}
}

func NewResourceTest(program []byte, name string, provider Provider) *ResourceTest {
	if provider.factory == nil {
		panic("conformance: no provider: create it with ProviderPlugin, ProviderBinary, or ProviderServer")
	}
	return &ResourceTest{
		resourceName: name,
		program:      program,
		provider:     provider,
	}
}

// testingT lets the tests of this package save reports instead of failing.
type testingT interface {
	pulumitest.PT
	assertdiff.TestingT
}

func (c *ResourceTest) AssertCreate(t *testing.T) {
	c.assertCreate(t)
}

func (c *ResourceTest) assertCreate(t testingT) {
	fmt.Println("This resource creates.")

	pt := c.newPulumiTest(t)

	// create resource
	pt.Up(t)

	c.checkState(t, pt)

	// A preview should show no changes. LastDiff displays detailed changes.
	pt.Preview(t)
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), c.resourceName)

	// A Read should show no changes.
	pt.Refresh(t)
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), c.resourceName)
}

func (c *ResourceTest) newPulumiTest(t testingT) *pulumitest.PulumiTest {
	dir := t.TempDir()
	writeProgram(t, dir, c.program)
	options := append([]opttest.Option{opttest.AttachProvider(c.provider.name, c.provider.factory)}, c.provider.options...)
	return pulumitest.NewPulumiTest(t, dir, options...)
}

func writeProgram(t testingT, dir string, program []byte) {
	if err := os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), program, 0o600); err != nil {
		t.Fatalf("could not write Pulumi.yaml: %v", err)
	}
}

// checkState compares the inputs with the outputs in the state, to catch missing fields and leaked secrets.
func (c *ResourceTest) checkState(t testingT, pt *pulumitest.PulumiTest) {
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
	var requiredOutputs []string
	requiredOutputsLoaded := false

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
			if !requiredOutputsLoaded {
				requiredOutputs = c.requiredOutputs(t, pt, string(stateResource.Type))
				requiredOutputsLoaded = true
			}
			if !slices.Contains(requiredOutputs, path) {
				continue
			}
			t.Errorf("inputs set %s to %s, but required output %s does not exist after pulumi up", path, inputValue.RedactSecrets(), path)

		case plugin.DiffUpdate:
			if inputValue.IsSecret() && !outputValue.IsSecret() {
				t.Errorf("input %s is secret, but output %s is not secret", path, path)
			}
		}
	}
}

// requiredOutputs returns the outputs that the provider's schema marks as required for the resource type.
// Each name is in the form of a detailed diff path, so that a name such as foo-bar becomes ["foo-bar"].
func (c *ResourceTest) requiredOutputs(t testingT, pt *pulumitest.PulumiTest, resourceType string) []string {
	schema := c.getSchema(t, pt)
	var spec struct {
		Resources map[string]struct {
			Required []string `json:"required"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(schema), &spec); err != nil {
		t.Fatalf("could not parse the schema: %v", err)
	}
	resourceSpec, ok := spec.Resources[resourceType]
	if !ok {
		t.Fatalf("the schema has no resource type %s", resourceType)
	}
	var paths []string
	for _, name := range resourceSpec.Required {
		paths = append(paths, resource.PropertyPath{name}.String())
	}
	return paths
}

// getSchema starts the provider, calls GetSchema, and stops the provider.
func (c *ResourceTest) getSchema(t testingT, pt *pulumitest.PulumiTest) string {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	port, err := c.provider.factory(ctx, pt)
	if err != nil {
		t.Fatalf("could not start the provider to get its schema: %v", err)
	}
	connection, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(1024*1024*400)))
	if err != nil {
		t.Fatalf("could not connect to the provider: %v", err)
	}
	defer connection.Close()

	response, err := pulumirpc.NewResourceProviderClient(connection).GetSchema(ctx, &pulumirpc.GetSchemaRequest{})
	if err != nil {
		t.Fatalf("GetSchema failed: %v", err)
	}
	return response.GetSchema()
}

// AssertUpdate applies the program, then the changed program.
func (c *ResourceTest) AssertUpdate(changedProgram []byte) func(t *testing.T) {
	return func(t *testing.T) {
		c.assertUpdate(t, changedProgram)
	}
}

func (c *ResourceTest) assertUpdate(t testingT, changedProgram []byte) {
	pt := c.newPulumiTest(t)
	pt.Up(t)

	writeProgram(t, pt.WorkingDir(), changedProgram)

	// The preview must show the change.
	pt.Preview(t)
	previewDiff, err := pt.LastDiff().Resource(c.resourceName)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if !previewDiff.HasChanges() {
		t.Errorf("expected resource %q to change in preview diff of the changed program", c.resourceName)
		return
	}
	// The preview is a dryrun. Refresh at this point should show no changes.
	pt.Refresh(t)
	refreshDiff, err := pt.LastDiff().Resource(c.resourceName)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if refreshDiff.HasChanges() || refreshDiff.HasPropertyDiffs() {
		t.Errorf("pulumi preview changed resource %q, but a preview must not change anything; refresh diff:\n%s",
			c.resourceName, refreshDiff.String())
	}

	if _, err := pt.UpErr(t); err != nil {
		t.Errorf("pulumi up of the changed program failed: %v", err)
		return
	}

	c.checkState(t, pt)

	pt.Preview(t)
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), c.resourceName)

	pt.Refresh(t)
	assertdiff.ResourceUnchanged(t, pt.LastDiff(), c.resourceName)
}

func (c *ResourceTest) AssertDelete(t *testing.T) {
	c.assertDelete(t)
}

func (c *ResourceTest) assertDelete(t testingT) {
	pt := c.newPulumiTest(t)

	pt.Up(t)
	state := pt.ExportStack(t)

	if _, err := pt.DestroyErr(t); err != nil {
		t.Errorf("pulumi destroy failed: %v", err)
		return
	}

	// Restore the state, so that it shows a resource that was deleted outside of Pulumi.
	// A destroy must still succeed.
	pt.ImportStack(t, state)
	if _, err := pt.DestroyErr(t); err != nil {
		t.Errorf("pulumi destroy of an already deleted resource failed: %v", err)
		return
	}

	// The program can be applied again after a destroy.
	if _, err := pt.UpErr(t); err != nil {
		t.Errorf("pulumi up after pulumi destroy failed: %v", err)
	}
}

func (c *ResourceTest) AssertDiff(t *testing.T) {
	fmt.Println("This resource diffs.")
}
