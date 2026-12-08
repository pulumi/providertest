package pulumitest

import (
	"errors"
	"testing"

	"github.com/pulumi/providertest/pulumitest/plandiff"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEventCollector_NormalClose(t *testing.T) {
	t.Parallel()

	c := newEventCollector()
	ch := c.channel()
	ch <- events.EngineEvent{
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
	close(ch)

	evts := c.finish(nil)
	require.Len(t, evts, 1)
	assert.Equal(t, apitype.OpCreate, evts[0].ResourcePreEvent.Metadata.Op)
}

func TestEventCollector_ErrorWithoutChannelCloseDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	c := newEventCollector()
	ch := c.channel()
	ch <- events.EngineEvent{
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
	cPrev.channel() <- events.EngineEvent{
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
	close(cPrev.channel())
	pt.recordLastDiff(plandiff.OpPreview, cPrev, nil)

	savedPreview := pt.LastDiff()
	require.NotNil(t, savedPreview)
	assert.Equal(t, plandiff.OpPreview, savedPreview.Operation)

	// Recording a subsequent Up replaces pt.LastDiff(), leaving savedPreview intact.
	cUp := newEventCollector()
	close(cUp.channel())
	pt.recordLastDiff(plandiff.OpUp, cUp, nil)

	assert.Equal(t, plandiff.OpUp, pt.LastDiff().Operation)
	assert.Equal(t, plandiff.OpPreview, savedPreview.Operation)
	assert.Len(t, savedPreview.Resources(), 1)
}
