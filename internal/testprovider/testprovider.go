// Package testprovider is a well-behaved fake provider for the tests of providertest.
// It has one resource, mock:index:Teapot, and keeps its objects in memory.
package testprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/blang/semver"

	"github.com/pulumi/providertest/providers"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
)

// Name is the package name of the provider in the schema and in programs.
const Name = "mock"

// Factory returns a ProviderFactory for the test provider.
func Factory() providers.ProviderFactory {
	provider := &mockProvider{objects: map[resource.ID]resource.PropertyMap{}}

	newServer := func(providers.PulumiTest) (pulumirpc.ResourceProviderServer, error) {
		return plugin.NewProviderServer(provider), nil
	}

	return providers.ResourceProviderFactory(newServer)
}

const mockSchema = `{
  "name": "mock",
  "version": "1.0.0",
  "resources": {
    "mock:index:Teapot": {
      "inputProperties": {
        "color": {"type": "string"},
        "capacity": {"type": "integer", "willReplaceOnChanges": true},
        "labels": {"type": "object", "additionalProperties": {"type": "string"}},
        "lid": {"$ref": "#/types/mock:index:Lid"}
      },
      "properties": {
        "color": {"type": "string"},
        "capacity": {"type": "integer"},
        "labels": {"type": "object", "additionalProperties": {"type": "string"}},
        "lid": {"$ref": "#/types/mock:index:Lid"}
      },
      "required": ["color", "capacity"]
    }
  },
  "types": {
    "mock:index:Lid": {
      "type": "object",
      "properties": {
        "material": {"type": "string"},
        "shape": {"type": "string"}
      },
      "required": ["material"]
    }
  }
}`

// A change to one of these inputs replaces the Teapot.
var replaceOnChanges = readReplaceOnChanges(mockSchema, "mock:index:Teapot")

// readReplaceOnChanges returns the inputs of the resource that have willReplaceOnChanges in the schema.
func readReplaceOnChanges(schema, resourceType string) []resource.PropertyKey {
	var spec struct {
		Resources map[string]struct {
			InputProperties map[string]struct {
				WillReplaceOnChanges bool `json:"willReplaceOnChanges"`
			} `json:"inputProperties"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(schema), &spec); err != nil {
		panic(fmt.Sprintf("invalid mock schema: %v", err))
	}
	var keys []resource.PropertyKey
	for name, property := range spec.Resources[resourceType].InputProperties {
		if property.WillReplaceOnChanges {
			keys = append(keys, resource.PropertyKey(name))
		}
	}
	return keys
}

// mockProvider is a well-behaved provider that keeps its objects in a map.
type mockProvider struct {
	plugin.UnimplementedProvider
	objects map[resource.ID]resource.PropertyMap
	nextID  int
}

func (m *mockProvider) Attach(address string) error {
	return nil
}

func (m *mockProvider) GetSchema(context.Context, plugin.GetSchemaRequest) (plugin.GetSchemaResponse, error) {
	return plugin.GetSchemaResponse{Schema: []byte(mockSchema)}, nil
}

func (m *mockProvider) GetPluginInfo(context.Context) (plugin.PluginInfo, error) {
	version := semver.MustParse("1.0.0")
	return plugin.PluginInfo{Version: &version}, nil
}

func (m *mockProvider) Configure(context.Context, plugin.ConfigureRequest) (plugin.ConfigureResponse, error) {
	return plugin.ConfigureResponse{}, nil
}

func (m *mockProvider) CheckConfig(_ context.Context, req plugin.CheckConfigRequest) (plugin.CheckConfigResponse, error) {
	return plugin.CheckConfigResponse{Properties: req.News}, nil
}

func (m *mockProvider) DiffConfig(context.Context, plugin.DiffConfigRequest) (plugin.DiffConfigResponse, error) {
	return plugin.DiffResult{Changes: plugin.DiffNone}, nil
}

func (m *mockProvider) Check(_ context.Context, req plugin.CheckRequest) (plugin.CheckResponse, error) {
	return plugin.CheckResponse{Properties: req.News}, nil
}

func (m *mockProvider) Create(_ context.Context, req plugin.CreateRequest) (plugin.CreateResponse, error) {
	if req.Preview {
		return plugin.CreateResponse{Properties: req.Properties, Status: resource.StatusOK}, nil
	}
	m.nextID++
	id := resource.ID(fmt.Sprintf("teapot-%d", m.nextID))
	m.objects[id] = req.Properties
	return plugin.CreateResponse{ID: id, Properties: req.Properties, Status: resource.StatusOK}, nil
}

func (m *mockProvider) Read(_ context.Context, req plugin.ReadRequest) (plugin.ReadResponse, error) {
	props, ok := m.objects[req.ID]
	if !ok {
		return plugin.ReadResponse{Status: resource.StatusOK}, nil
	}
	return plugin.ReadResponse{
		ReadResult: plugin.ReadResult{ID: req.ID, Inputs: props, Outputs: props},
		Status:     resource.StatusOK,
	}, nil
}

func (m *mockProvider) Diff(_ context.Context, req plugin.DiffRequest) (plugin.DiffResponse, error) {
	changed := req.OldInputs.Diff(req.NewInputs).ChangedKeys()
	if len(changed) == 0 {
		return plugin.DiffResult{Changes: plugin.DiffNone}, nil
	}
	result := plugin.DiffResult{Changes: plugin.DiffSome, ChangedKeys: changed}
	for _, key := range changed {
		if slices.Contains(replaceOnChanges, key) {
			result.ReplaceKeys = append(result.ReplaceKeys, key)
		}
	}
	return result, nil
}

func (m *mockProvider) Update(_ context.Context, req plugin.UpdateRequest) (plugin.UpdateResponse, error) {
	if req.Preview {
		return plugin.UpdateResponse{Properties: req.NewInputs, Status: resource.StatusOK}, nil
	}
	if _, ok := m.objects[req.ID]; !ok {
		return plugin.UpdateResponse{Status: resource.StatusOK}, fmt.Errorf("teapot %s not found", req.ID)
	}
	m.objects[req.ID] = req.NewInputs
	return plugin.UpdateResponse{Properties: req.NewInputs, Status: resource.StatusOK}, nil
}

func (m *mockProvider) Delete(_ context.Context, req plugin.DeleteRequest) (plugin.DeleteResponse, error) {
	delete(m.objects, req.ID)
	return plugin.DeleteResponse{Status: resource.StatusOK}, nil
}
