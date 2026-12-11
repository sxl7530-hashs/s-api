package openai

import (
	"sync"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

// realtimeMetricsUsageTracker pairs each accepted response.create with its
// terminal usage. If the socket ends first, its missing usage stays visible.
type realtimeMetricsUsageTracker struct {
	mu        sync.Mutex
	channelID int
	pending   int
	closed    bool
}

func newRealtimeMetricsUsageTracker(channelID int) *realtimeMetricsUsageTracker {
	return &realtimeMetricsUsageTracker{channelID: channelID}
}

func (tracker *realtimeMetricsUsageTracker) begin(channelType int) {
	if tracker == nil || !model_setting.IsChannelUsageMetricsEnabled() {
		return
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.closed {
		return
	}
	service.RecordChannelActualAttempt(tracker.channelID, channelType)
	tracker.pending++
}

func (tracker *realtimeMetricsUsageTracker) finish(usage *dto.RealtimeUsage) {
	if tracker == nil {
		return
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.closed {
		return
	}
	matched := tracker.pending > 0
	if matched {
		tracker.pending--
	}
	if usage != nil || matched {
		tracker.record(usage)
	}
}

func (tracker *realtimeMetricsUsageTracker) close() {
	if tracker == nil {
		return
	}
	tracker.mu.Lock()
	tracker.closed = true
	pending := tracker.pending
	tracker.pending = 0
	tracker.mu.Unlock()
	for range pending {
		tracker.record(nil)
	}
}

func (tracker *realtimeMetricsUsageTracker) record(usage *dto.RealtimeUsage) {
	if !model_setting.IsChannelUsageMetricsEnabled() {
		return
	}
	if usage == nil {
		service.RecordChannelActualUsage(tracker.channelID, nil)
		return
	}
	service.RecordChannelActualUsage(tracker.channelID, dto.NewOpenAIResponsesBillingUsage(&dto.Usage{
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		TotalTokens:  usage.TotalTokens,
	}))
}
