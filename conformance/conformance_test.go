package conformance

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/pulumi/providertest/providers"
	"github.com/pulumi/providertest/pulumitest/opttest"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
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

const randomStringProgram = `name: conformance
runtime: yaml
resources:
  my-string:
    type: random:index:RandomString
    properties:
      length: 16
    options:
      version: 4.21.1
`

// The secret is nested on purpose: the engine itself re-marks an output secret
// when the input with the same top-level key is secret, so only nested secrets can leak.
const randomStringNestedSecretProgram = `name: conformance
runtime: yaml
resources:
  my-string:
    type: random:index:RandomString
    properties:
      length: 16
      keepers:
        color:
          fn::secret: blue
    options:
      version: 4.21.1
`

// randomWithInterceptors is the real Random provider, with the given gRPC methods replaced.
func randomWithInterceptors(t *testing.T, interceptors providers.ProviderInterceptors) Provider {
	// YAML needs the plugin on disk to read its schema.
	_, err := providers.DownloadPluginBinary("random", "4.21.1")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	factory := providers.ProviderInterceptFactory(ctx, providers.DownloadPluginBinaryFactory("random", "4.21.1"), interceptors)
	return Provider{option: opttest.AttachProvider("random", factory)}
}

func TestAssertCreateReturnsNothingOnWorkingResource(t *testing.T) {
	c := NewResourceTest([]byte(randomStringNestedSecretProgram), "my-string", ProviderPlugin("random", "4.21.1"))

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
			name:    "InputMissingFromOutputs",
			program: randomStringProgram,
			interceptors: providers.ProviderInterceptors{
				Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
					resp, err := client.Create(ctx, in)
					if err == nil {
						delete(resp.Properties.Fields, "length")
					}
					return resp, err
				},
			},
			wantReport: "inputs set length to {16}, but length does not exist in outputs after pulumi up",
		},
		{
			name:    "LeakedSecret",
			program: randomStringNestedSecretProgram,
			interceptors: providers.ProviderInterceptors{
				// Claim secret support, so the engine sends the secret marks to the provider.
				Configure: func(ctx context.Context, in *pulumirpc.ConfigureRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ConfigureResponse, error) {
					resp, err := client.Configure(ctx, in)
					if err == nil {
						resp.AcceptSecrets = true
					}
					return resp, err
				},
				// Accept the inputs as they are, secret marks included.
				Check: func(ctx context.Context, in *pulumirpc.CheckRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CheckResponse, error) {
					return &pulumirpc.CheckResponse{Inputs: in.News}, nil
				},
				Create: func(ctx context.Context, in *pulumirpc.CreateRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.CreateResponse, error) {
					resp, err := client.Create(ctx, in)
					if err == nil {
						resp.Properties.Fields["keepers"] = structpb.NewStructValue(&structpb.Struct{
							Fields: map[string]*structpb.Value{"color": structpb.NewStringValue("blue")},
						})
					}
					return resp, err
				},
			},
			wantReport: "input keepers.color is secret, but output keepers.color is not secret",
		},
		{
			name:    "PreviewChanges",
			program: randomStringProgram,
			interceptors: providers.ProviderInterceptors{
				Diff: func(ctx context.Context, in *pulumirpc.DiffRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.DiffResponse, error) {
					return &pulumirpc.DiffResponse{
						Changes: pulumirpc.DiffResponse_DIFF_SOME,
						Diffs:   []string{"length"},
					}, nil
				},
			},
			wantReport: `expected resource "my-string" to be unchanged in preview diff`,
		},
		{
			name:    "RefreshChanges",
			program: randomStringProgram,
			interceptors: providers.ProviderInterceptors{
				Read: func(ctx context.Context, in *pulumirpc.ReadRequest, client pulumirpc.ResourceProviderClient) (*pulumirpc.ReadResponse, error) {
					resp, err := client.Read(ctx, in)
					if err == nil {
						resp.Inputs.Fields["length"] = structpb.NewNumberValue(17)
						resp.Properties.Fields["length"] = structpb.NewNumberValue(17)
					}
					return resp, err
				},
			},
			wantReport: `expected resource "my-string" to be unchanged in refresh diff`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewResourceTest([]byte(tt.program), "my-string", randomWithInterceptors(t, tt.interceptors))

			rt := &recordingT{T: t}
			c.assertCreate(rt)

			require.NotEmpty(t, rt.errors)
			require.Contains(t, rt.errors[0], tt.wantReport)
		})
	}
}
