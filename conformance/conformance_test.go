package conformance

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/pulumi/providertest/internal/testprovider"
	"github.com/pulumi/providertest/providers"
	"github.com/pulumi/providertest/pulumitest/opttest"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
)

// recordingT records the problems an assertion reports, instead of failing the test.
// Setup failures (Fatalf) still fail the test.
type recordingT struct {
	*testing.T
	errors []string
}

func (r *recordingT) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

const teapotProgram = `name: conformance
runtime: yaml
resources:
  my-teapot:
    type: mock:index:Teapot
    properties:
      color: green
      capacity: 2
`

// The secret is nested on purpose: the engine itself re-marks an output secret
// when the input with the same top-level key is secret, so only nested secrets can leak.
const teapotNestedSecretProgram = `name: conformance
runtime: yaml
resources:
  my-teapot:
    type: mock:index:Teapot
    properties:
      color: green
      capacity: 2
      labels:
        room:
          fn::secret: kitchen
`

const teapotRecoloredProgram = `name: conformance
runtime: yaml
resources:
  my-teapot:
    type: mock:index:Teapot
    properties:
      color: blue
      capacity: 2
      labels:
        room: kitchen
`

const teapotResizedProgram = `name: conformance
runtime: yaml
resources:
  my-teapot:
    type: mock:index:Teapot
    properties:
      color: green
      capacity: 3
`

const teapotLidProgram = `name: conformance
runtime: yaml
resources:
  my-teapot:
    type: mock:index:Teapot
    properties:
      color: green
      capacity: 2
      lid:
        material: steel
        shape: round
`

const teapotGlassLidProgram = `name: conformance
runtime: yaml
resources:
  my-teapot:
    type: mock:index:Teapot
    properties:
      color: green
      capacity: 2
      lid:
        material: glass
        shape: round
`

const teapotSquareLidProgram = `name: conformance
runtime: yaml
resources:
  my-teapot:
    type: mock:index:Teapot
    properties:
      color: green
      capacity: 2
      lid:
        material: steel
        shape: square
`

// mockWithInterceptors is the test provider, with the given gRPC methods replaced.
func mockWithInterceptors(interceptors providers.ProviderInterceptors) Provider {
	factory := providers.ProviderInterceptFactory(context.Background(), testprovider.Factory(), interceptors)
	return Provider{
		name:    testprovider.Name,
		factory: factory,
		// The mock package is not published, so pulumi install must not look for it.
		options: []opttest.Option{opttest.SkipInstall()},
	}
}

func TestAssertCreateReturnsNothingOnWorkingResource(t *testing.T) {
	c := NewResourceTest([]byte(teapotNestedSecretProgram), "my-teapot", mockWithInterceptors(providers.ProviderInterceptors{}))

	c.AssertCreate(t)
}

func TestAssertCreate(t *testing.T) {
	tests := []struct {
		name         string
		program      string
		interceptors providers.ProviderInterceptors
		wantReport   string
	}{
		{
			name:    "RequiredOutputMissing",
			program: teapotProgram,
			interceptors: providers.ProviderInterceptors{
				Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
					resp, err := client.Create(ctx, in)
					if err == nil {
						delete(resp.Properties.Fields, "color")
					}
					return resp, err
				},
			},
			wantReport: "inputs set color to {green}, but required output color does not exist after pulumi up",
		},
		{
			name:    "OptionalOutputMissing",
			program: teapotNestedSecretProgram,
			interceptors: providers.ProviderInterceptors{
				Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
					resp, err := client.Create(ctx, in)
					if err == nil {
						delete(resp.Properties.Fields, "labels")
					}
					return resp, err
				},
				Read: func(ctx context.Context, in *pulumirpc.ReadRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ReadResponse, error) {
					resp, err := client.Read(ctx, in)
					if err == nil && resp.GetId() != "" {
						delete(resp.Properties.Fields, "labels")
					}
					return resp, err
				},
			},
			wantReport: "",
		},
		{
			name:    "NestedRequiredOutputMissing",
			program: teapotLidProgram,
			interceptors: providers.ProviderInterceptors{
				Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
					resp, err := client.Create(ctx, in)
					if err == nil {
						delete(resp.Properties.Fields["lid"].GetStructValue().GetFields(), "material")
					}
					return resp, err
				},
			},
			wantReport: "inputs set lid.material to {steel}, but required output lid.material does not exist after pulumi up",
		},
		{
			name:    "NestedOptionalOutputMissing",
			program: teapotLidProgram,
			interceptors: providers.ProviderInterceptors{
				Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
					resp, err := client.Create(ctx, in)
					if err == nil {
						delete(resp.Properties.Fields["lid"].GetStructValue().GetFields(), "shape")
					}
					return resp, err
				},
				Read: func(ctx context.Context, in *pulumirpc.ReadRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ReadResponse, error) {
					resp, err := client.Read(ctx, in)
					if err == nil && resp.GetId() != "" {
						delete(resp.Properties.Fields["lid"].GetStructValue().GetFields(), "shape")
					}
					return resp, err
				},
			},
			wantReport: "",
		},
		{
			name:    "LeakedSecret",
			program: teapotNestedSecretProgram,
			interceptors: providers.ProviderInterceptors{
				// Claim secret support, so the engine sends the secret marks to the provider.
				Configure: func(ctx context.Context, in *pulumirpc.ConfigureRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ConfigureResponse, error) {
					resp, err := client.Configure(ctx, in)
					if err == nil {
						resp.AcceptSecrets = true
					}
					return resp, err
				},
				Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
					resp, err := client.Create(ctx, in)
					if err == nil {
						resp.Properties.Fields["labels"] = structpb.NewStructValue(&structpb.Struct{
							Fields: map[string]*structpb.Value{"room": structpb.NewStringValue("kitchen")},
						})
					}
					return resp, err
				},
			},
			wantReport: "input labels.room is secret, but output labels.room is not secret",
		},
		{
			name:    "PreviewChanges",
			program: teapotProgram,
			interceptors: providers.ProviderInterceptors{
				Diff: func(ctx context.Context, in *pulumirpc.DiffRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.DiffResponse, error) {
					return &pulumirpc.DiffResponse{
						Changes: pulumirpc.DiffResponse_DIFF_SOME,
						Diffs:   []string{"color"},
					}, nil
				},
			},
			wantReport: `expected resource "my-teapot" to be unchanged in preview diff`,
		},
		{
			name:    "RefreshChanges",
			program: teapotProgram,
			interceptors: providers.ProviderInterceptors{
				Read: func(ctx context.Context, in *pulumirpc.ReadRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ReadResponse, error) {
					resp, err := client.Read(ctx, in)
					if err == nil && resp.GetId() != "" {
						resp.Inputs.Fields["color"] = structpb.NewStringValue("blue")
						resp.Properties.Fields["color"] = structpb.NewStringValue("blue")
					}
					return resp, err
				},
			},
			wantReport: `expected resource "my-teapot" to be unchanged in refresh diff`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewResourceTest([]byte(tt.program), "my-teapot", mockWithInterceptors(tt.interceptors))

			rt := &recordingT{T: t}
			c.assertCreate(rt)

			if tt.wantReport == "" {
				require.Empty(t, rt.errors)
				return
			}
			require.NotEmpty(t, rt.errors)
			require.Contains(t, rt.errors[0], tt.wantReport)
		})
	}
}

func TestAssertDeleteReturnsNothingOnWorkingResource(t *testing.T) {
	c := NewResourceTest([]byte(teapotProgram), "my-teapot", mockWithInterceptors(providers.ProviderInterceptors{}))

	c.AssertDelete(t)
}

func TestAssertDelete(t *testing.T) {
	tests := []struct {
		name         string
		interceptors providers.ProviderInterceptors
		wantReport   string
	}{
		{
			name:         "DeleteFails",
			interceptors: deleteFailsOnCall(1),
			wantReport:   "pulumi destroy failed:",
		},
		{
			name:         "DeleteOfAlreadyDeletedResourceFails",
			interceptors: deleteFailsOnCall(2),
			wantReport:   "pulumi destroy of an already deleted resource failed:",
		},
		{
			name:         "CreateAfterDestroyFails",
			interceptors: createFailsOnCall(2),
			wantReport:   "pulumi up after pulumi destroy failed:",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewResourceTest([]byte(teapotProgram), "my-teapot", mockWithInterceptors(tt.interceptors))

			rt := &recordingT{T: t}
			c.assertDelete(rt)

			require.NotEmpty(t, rt.errors)
			require.Contains(t, rt.errors[0], tt.wantReport)
		})
	}
}

func TestAssertUpdateReturnsNothingOnWorkingResource(t *testing.T) {
	t.Run("Update", func(t *testing.T) {
		c := NewResourceTest([]byte(teapotProgram), "my-teapot", mockWithInterceptors(providers.ProviderInterceptors{}))
		c.AssertUpdate([]byte(teapotRecoloredProgram))(t)
	})
	t.Run("Replace", func(t *testing.T) {
		c := NewResourceTest([]byte(teapotProgram), "my-teapot", mockWithInterceptors(providers.ProviderInterceptors{}))
		c.AssertUpdate([]byte(teapotResizedProgram))(t)
	})
	t.Run("NestedUpdate", func(t *testing.T) {
		c := NewResourceTest([]byte(teapotLidProgram), "my-teapot", mockWithInterceptors(providers.ProviderInterceptors{}))
		c.AssertUpdate([]byte(teapotSquareLidProgram))(t)
	})
	t.Run("NestedReplace", func(t *testing.T) {
		c := NewResourceTest([]byte(teapotLidProgram), "my-teapot", mockWithInterceptors(providers.ProviderInterceptors{}))
		c.AssertUpdate([]byte(teapotGlassLidProgram))(t)
	})
}

func TestAssertUpdate(t *testing.T) {
	tests := []struct {
		name         string
		interceptors providers.ProviderInterceptors
		wantReport   string
	}{
		{
			name: "ChangesAfterRefresh",
			interceptors: providers.ProviderInterceptors{
				// Read returns the color in the form that the API uses.
				Read: func(ctx context.Context, in *pulumirpc.ReadRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ReadResponse, error) {
					resp, err := client.Read(ctx, in)
					if err == nil && resp.GetId() != "" {
						resp.Inputs.Fields["color"] = structpb.NewStringValue("GREEN")
						resp.Properties.Fields["color"] = structpb.NewStringValue("GREEN")
					}
					return resp, err
				},
			},
			wantReport: `after pulumi refresh, Diff reports changes to resource "my-teapot" for the same program`,
		},
		{
			name: "ChangedProgramShowsNoChange",
			interceptors: providers.ProviderInterceptors{
				Diff: func(ctx context.Context, in *pulumirpc.DiffRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.DiffResponse, error) {
					return &pulumirpc.DiffResponse{Changes: pulumirpc.DiffResponse_DIFF_NONE}, nil
				},
			},
			wantReport: `Diff reports no change to resource "my-teapot" for the changed program`,
		},
		{
			name: "PreviewChangesResource",
			interceptors: providers.ProviderInterceptors{
				// Apply the change even during the preview.
				Update: func(ctx context.Context, in *pulumirpc.UpdateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.UpdateResponse, error) {
					in.Preview = false
					return client.Update(ctx, in)
				},
			},
			wantReport: `pulumi preview changed resource "my-teapot", but a preview must not change anything`,
		},
		{
			name: "UpdateFails",
			interceptors: providers.ProviderInterceptors{
				Update: func(ctx context.Context, in *pulumirpc.UpdateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.UpdateResponse, error) {
					if in.GetPreview() {
						return client.Update(ctx, in)
					}
					return nil, errors.New("update failed")
				},
			},
			wantReport: "The preview showed an update. If the API cannot change one of the changed inputs after create, Diff must return it as a replace.",
		},
		{
			name: "RequiredOutputMissing",
			interceptors: providers.ProviderInterceptors{
				Update: func(ctx context.Context, in *pulumirpc.UpdateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.UpdateResponse, error) {
					resp, err := client.Update(ctx, in)
					if err == nil {
						delete(resp.Properties.Fields, "color")
					}
					return resp, err
				},
			},
			wantReport: "inputs set color to {blue}, but required output color does not exist after pulumi up",
		},
		{
			name: "OptionalOutputMissing",
			interceptors: providers.ProviderInterceptors{
				Update: func(ctx context.Context, in *pulumirpc.UpdateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.UpdateResponse, error) {
					resp, err := client.Update(ctx, in)
					if err == nil {
						delete(resp.Properties.Fields, "labels")
					}
					return resp, err
				},
				Read: func(ctx context.Context, in *pulumirpc.ReadRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ReadResponse, error) {
					resp, err := client.Read(ctx, in)
					if err == nil && resp.GetId() != "" {
						delete(resp.Properties.Fields, "labels")
					}
					return resp, err
				},
			},
			wantReport: "",
		},
		{
			name: "RefreshChanges",
			interceptors: providers.ProviderInterceptors{
				// Read always finds the original color.
				Read: func(ctx context.Context, in *pulumirpc.ReadRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ReadResponse, error) {
					resp, err := client.Read(ctx, in)
					if err == nil && resp.GetId() != "" {
						resp.Inputs.Fields["color"] = structpb.NewStringValue("green")
						resp.Properties.Fields["color"] = structpb.NewStringValue("green")
					}
					return resp, err
				},
			},
			wantReport: `expected resource "my-teapot" to be unchanged in refresh diff`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewResourceTest([]byte(teapotProgram), "my-teapot", mockWithInterceptors(tt.interceptors))

			rt := &recordingT{T: t}
			c.assertUpdate(rt, []byte(teapotRecoloredProgram))

			if tt.wantReport == "" {
				require.Empty(t, rt.errors)
				return
			}
			require.NotEmpty(t, rt.errors)
			require.Contains(t, rt.errors[0], tt.wantReport)
		})
	}
}

// deleteFailsOnCall fails only the given Delete call, so that the cleanup destroy of the stack succeeds.
func deleteFailsOnCall(failingCall int) providers.ProviderInterceptors {
	calls := 0
	return providers.ProviderInterceptors{
		Delete: func(ctx context.Context, in *pulumirpc.DeleteRequest, client pulumirpc.ResourceProviderClient) (*emptypb.Empty, error) {
			calls++
			if calls == failingCall {
				return nil, errors.New("delete failed")
			}
			return client.Delete(ctx, in)
		},
	}
}

// createFailsOnCall fails only the given Create call.
func createFailsOnCall(failingCall int) providers.ProviderInterceptors {
	calls := 0
	return providers.ProviderInterceptors{
		Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
			calls++
			if calls == failingCall {
				return nil, errors.New("create failed")
			}
			return client.Create(ctx, in)
		},
	}
}
