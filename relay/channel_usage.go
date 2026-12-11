package relay

import (
	"net/http"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// doChannelResponse observes the final provider usage exactly once per relay
// attempt, including partial responses. It does not change settlement or SSE.
func doChannelResponse(adaptor channel.Adaptor, c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	info.ChannelMetricsUsage = nil
	usage, apiErr := adaptor.DoResponse(c, resp, info)
	if info.RelayMode == relayconstant.RelayModeRealtime || !collectChannelUsageMetrics(info.ChannelType, info.ChannelOtherSettings.AwsApiType) {
		return usage, apiErr
	}
	recordChannelResponseUsage(info, usage)
	return usage, apiErr
}

func collectChannelUsageMetrics(channelType int, awsAPIType dto.AwsApiType) bool {
	if channelType == constant.ChannelTypeAws && awsAPIType != dto.AwsApiTypeMantle {
		return false
	}
	if channelType == constant.ChannelTypeAws {
		return model_setting.IsAwsUsageMetricsEnabled()
	}
	return model_setting.IsChannelUsageMetricsEnabled()
}

func recordChannelResponseUsage(info *relaycommon.RelayInfo, usage any) {
	snapshot := info.ChannelMetricsUsage
	if snapshot == nil {
		if u, ok := usage.(*dto.Usage); ok && u != nil {
			snapshot = u.BillingUsage
		}
	}
	service.RecordProviderActualUsage(info.ChannelId, info.ChannelType, snapshot)
	// A raw snapshot can be partial even when the protocol completed normally:
	// settlement may have filled the missing output with a local estimate.
	incomplete := false
	if u, ok := usage.(*dto.Usage); ok && u != nil && u.BillingUsage != nil {
		incomplete = u.BillingUsage.Estimated
	}
	if snapshot != nil && info.StreamStatus != nil {
		outcome := info.StreamStatus.OutcomeSnapshot()
		abnormal := outcome.HasErrors || outcome.Response == relaycommon.ResponseOutcomeFailed || outcome.Response == relaycommon.ResponseOutcomeCancelled
		if outcome.ExpectsTerminal && outcome.Response == relaycommon.ResponseOutcomeUnknown {
			abnormal = true
		}
		switch outcome.EndReason {
		case relaycommon.StreamEndReasonTimeout, relaycommon.StreamEndReasonClientGone, relaycommon.StreamEndReasonScannerErr, relaycommon.StreamEndReasonPanic, relaycommon.StreamEndReasonPingFail:
			abnormal = true
		}
		incomplete = incomplete || abnormal
	}
	if snapshot != nil && !snapshot.Estimated && incomplete {
		service.RecordProviderActualUsage(info.ChannelId, info.ChannelType, nil)
	}

	info.ChannelMetricsUsage = nil
}
