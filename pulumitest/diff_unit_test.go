package pulumitest

import (
	"errors"
	"testing"

	"github.com/pulumi/providertest/pulumitest/plandiff"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optdestroy"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optpreview"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optrefresh"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEventCollector_NormalClose(t *testing.T) {
	t.Parallel()

	c := newEventCollector()
	c.ch <- events.EngineEvent{
		EngineEvent: apitype.EngineEvent{
			ResourcePreEvent: &apitype.ResourcePreEvent{
				Metadata: apitype.StepEventMetadata{
					Op:   apitype.OpCreate,
					URN:  "urn:pulumi:dev::p::random:index/randomPet:RandomPet::pet",
					Type: "random:index/randomPet:RandomPet",
				},
			},
		},
	}
	close(c.ch)

	evts := c.finish(nil)
	require.Len(t, evts, 1)
	assert.Equal(t, apitype.OpCreate, evts[0].ResourcePreEvent.Metadata.Op)
}

func TestEventCollector_ErrorWithoutChannelCloseDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	c := newEventCollector()
	c.ch <- events.EngineEvent{
		EngineEvent: apitype.EngineEvent{
			ResourcePreEvent: &apitype.ResourcePreEvent{
				Metadata: apitype.StepEventMetadata{
					Op:   apitype.OpUpdate,
					URN:  "urn:pulumi:dev::p::random:index/randomPet:RandomPet::pet",
					Type: "random:index/randomPet:RandomPet",
				},
			},
		},
	}

	// Simulate an operation error where auto did not close the receiver channel.
	evts := c.finish(errors.New("expect-no-changes failed"))
	require.Len(t, evts, 1)
	assert.Equal(t, apitype.OpUpdate, evts[0].ResourcePreEvent.Metadata.Op)
}

func TestLastDiffUnit_SnapshotAndErrorBehavior(t *testing.T) {
	t.Parallel()

	pt := &PulumiTest{}
	assert.Nil(t, pt.LastDiff())

	// Recording on an error with zero events keeps LastDiff nil.
	cEmpty := newEventCollector()
	pt.recordLastDiff(plandiff.OpPreview, cEmpty, errors.New("cli failed to start"))
	assert.Nil(t, pt.LastDiff())

	// Recording preview events creates an immutable snapshot.
	cPrev := newEventCollector()
	cPrev.ch <- events.EngineEvent{
		EngineEvent: apitype.EngineEvent{
			ResourcePreEvent: &apitype.ResourcePreEvent{
				Metadata: apitype.StepEventMetadata{
					Op:   apitype.OpCreate,
					URN:  "urn:pulumi:dev::p::random:index/randomPet:RandomPet::pet",
					Type: "random:index/randomPet:RandomPet",
				},
			},
		},
	}
	close(cPrev.ch)
	pt.recordLastDiff(plandiff.OpPreview, cPrev, nil)

	savedPreview := pt.LastDiff()
	require.NotNil(t, savedPreview)
	assert.Equal(t, plandiff.OpPreview, savedPreview.Operation)

	// Recording a subsequent Up replaces pt.LastDiff(), leaving savedPreview intact.
	cUp := newEventCollector()
	close(cUp.ch)
	pt.recordLastDiff(plandiff.OpUp, cUp, nil)

	assert.Equal(t, plandiff.OpUp, pt.LastDiff().Operation)
	assert.Equal(t, plandiff.OpPreview, savedPreview.Operation)
	assert.Len(t, savedPreview.Resources(), 1)
}

func TestAppendEventStream_PreservesCallerStreams(t *testing.T) {
	t.Parallel()

	caller1 := make(chan events.EngineEvent, 1)
	caller2 := make(chan events.EngineEvent, 1)
	collector := make(chan events.EngineEvent, 1)
	callerSlice := []chan<- events.EngineEvent{caller1, caller2}

	assertStreams := func(t *testing.T, got []chan<- events.EngineEvent) {
		t.Helper()
		require.Len(t, got, 3)
		assert.Equal(t, (chan<- events.EngineEvent)(caller1), got[0])
		assert.Equal(t, (chan<- events.EngineEvent)(caller2), got[1])
		assert.Equal(t, (chan<- events.EngineEvent)(collector), got[2])
	}

	t.Run("preview", func(t *testing.T) {
		opts := &optpreview.Options{}
		optpreview.EventStreams(callerSlice...).ApplyOption(opts)
		appendPreviewEventStream{ch: collector}.ApplyOption(opts)
		assertStreams(t, opts.EventStreams)
	})

	t.Run("up", func(t *testing.T) {
		opts := &optup.Options{}
		optup.EventStreams(callerSlice...).ApplyOption(opts)
		appendUpEventStream{ch: collector}.ApplyOption(opts)
		assertStreams(t, opts.EventStreams)
	})

	t.Run("refresh", func(t *testing.T) {
		opts := &optrefresh.Options{}
		optrefresh.EventStreams(callerSlice...).ApplyOption(opts)
		appendRefreshEventStream{ch: collector}.ApplyOption(opts)
		assertStreams(t, opts.EventStreams)
	})

	t.Run("destroy", func(t *testing.T) {
		opts := &optdestroy.Options{}
		optdestroy.EventStreams(callerSlice...).ApplyOption(opts)
		appendDestroyEventStream{ch: collector}.ApplyOption(opts)
		assertStreams(t, opts.EventStreams)
	})
}
