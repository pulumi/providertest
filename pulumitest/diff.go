package pulumitest

import (
	"slices"
	"time"

	"github.com/pulumi/providertest/pulumitest/plandiff"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/events"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optdestroy"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optpreview"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optrefresh"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
)

type appendPreviewEventStream struct{ ch chan<- events.EngineEvent }

func (o appendPreviewEventStream) ApplyOption(opts *optpreview.Options) {
	opts.EventStreams = append(slices.Clone(opts.EventStreams), o.ch)
}

type appendUpEventStream struct{ ch chan<- events.EngineEvent }

func (o appendUpEventStream) ApplyOption(opts *optup.Options) {
	opts.EventStreams = append(slices.Clone(opts.EventStreams), o.ch)
}

type appendRefreshEventStream struct{ ch chan<- events.EngineEvent }

func (o appendRefreshEventStream) ApplyOption(opts *optrefresh.Options) {
	opts.EventStreams = append(slices.Clone(opts.EventStreams), o.ch)
}

type appendDestroyEventStream struct{ ch chan<- events.EngineEvent }

func (o appendDestroyEventStream) ApplyOption(opts *optdestroy.Options) {
	opts.EventStreams = append(slices.Clone(opts.EventStreams), o.ch)
}

// LastDiff returns the translated user-facing diff from the most recent
// Preview, Up, Refresh, or Destroy operation (or PreviewProviderUpgrade).
// Each returned *plandiff.PlanDiff is an immutable snapshot, so callers can
// save it across subsequent operations. Returns nil if no operation has
// recorded events yet.
func (pt *PulumiTest) LastDiff() *plandiff.PlanDiff {
	pt.lastDiffMu.RLock()
	defer pt.lastDiffMu.RUnlock()
	return pt.lastDiff
}

// SetLastDiff sets the diff returned by LastDiff. This is primarily used by
// helpers such as providertest.PreviewProviderUpgrade that execute on a
// temporary copy of PulumiTest and propagate the resulting diff back.
func (pt *PulumiTest) SetLastDiff(diff *plandiff.PlanDiff) {
	pt.lastDiffMu.Lock()
	defer pt.lastDiffMu.Unlock()
	pt.lastDiff = diff
}

func (pt *PulumiTest) recordLastDiff(op plandiff.Operation, collector *eventCollector, opErr error) {
	evts := collector.finish(opErr)
	if opErr != nil && len(evts) == 0 {
		pt.SetLastDiff(nil)
		return
	}
	pt.SetLastDiff(plandiff.FromEvents(op, evts))
}

type eventCollector struct {
	ch     chan events.EngineEvent
	stopCh chan struct{}
	doneCh chan struct{}
	events []events.EngineEvent
}

func newEventCollector() *eventCollector {
	c := &eventCollector{
		ch:     make(chan events.EngineEvent, 256),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	go c.run()
	return c
}

func (c *eventCollector) run() {
	defer close(c.doneCh)
	for {
		select {
		case ev, ok := <-c.ch:
			if !ok {
				return
			}
			c.events = append(c.events, ev)
		case <-c.stopCh:
			for {
				select {
				case ev, ok := <-c.ch:
					if !ok {
						return
					}
					c.events = append(c.events, ev)
				default:
					return
				}
			}
		}
	}
}

func (c *eventCollector) finish(opErr error) []events.EngineEvent {
	if opErr == nil {
		<-c.doneCh
		return c.events
	}
	select {
	case <-c.doneCh:
	case <-time.After(100 * time.Millisecond):
		close(c.stopCh)
		<-c.doneCh
	}
	return c.events
}
