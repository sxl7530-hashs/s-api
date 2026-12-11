package service

import (
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
)

// RecordChannelActualAttempt never waits for Redis. AWS SDK attempts already
// have a separate hook, including SDK retries; do not count them twice.
func RecordChannelActualAttempt(channelID, channelType int) {
	if channelID <= 0 || channelType == constant.ChannelTypeAws || !model_setting.IsChannelUsageMetricsEnabled() {
		return
	}
	RecordBedrockActualAttempt(channelID)
}

// RecordChannelActualUsage accepts only original provider usage. Accounting
// fallbacks and estimated completions must never become dashboard facts.
func RecordChannelActualUsage(channelID int, usage *dto.BillingUsage) {
	RecordProviderActualUsage(channelID, 0, usage)
}

// RecordProviderActualUsage routes AWS Mantle usage through the established AWS
// switch and all other providers through the all-channel metrics switch.
func RecordProviderActualUsage(channelID, channelType int, usage *dto.BillingUsage) {
	if channelID <= 0 {
		return
	}
	if channelType == constant.ChannelTypeAws {
		if !model_setting.IsAwsUsageMetricsEnabled() {
			return
		}
	} else if !model_setting.IsChannelUsageMetricsEnabled() {
		return
	}
	total, known := channelActualTokens(usage)
	RecordBedrockActualTokens(channelID, total, known)
}

func channelActualTokens(usage *dto.BillingUsage) (int, bool) {
	if usage == nil || usage.Estimated {
		return 0, false
	}
	var parts []int
	switch {
	case usage.ClaudeUsage != nil:
		u := usage.ClaudeUsage
		cacheWrite := u.CacheCreationInputTokens
		if cacheWrite == 0 && u.CacheCreation == nil {
			parts = append(parts, u.ClaudeCacheCreation5mTokens, u.ClaudeCacheCreation1hTokens)
		}
		if cacheWrite == 0 && u.CacheCreation != nil {
			if u.CacheCreation.Ephemeral5mInputTokens < 0 || u.CacheCreation.Ephemeral1hInputTokens < 0 || u.CacheCreation.Ephemeral5mInputTokens > 2147483647-u.CacheCreation.Ephemeral1hInputTokens {
				return 0, false
			}
			cacheWrite = u.CacheCreation.Ephemeral5mInputTokens + u.CacheCreation.Ephemeral1hInputTokens
		}
		parts = append(parts, u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, cacheWrite)
	case usage.GeminiUsageMetadata != nil:
		u := usage.GeminiUsageMetadata
		if u.TotalTokenCount < 0 || u.PromptTokenCount < 0 || u.CandidatesTokenCount < 0 || u.ToolUsePromptTokenCount < 0 || u.ThoughtsTokenCount < 0 {
			return 0, false
		}
		if u.TotalTokenCount > 0 {
			parts = []int{u.TotalTokenCount}
		} else {
			parts = []int{u.PromptTokenCount, u.ToolUsePromptTokenCount, u.CandidatesTokenCount, u.ThoughtsTokenCount}
		}
	case usage.OpenAIUsage != nil:
		u := usage.OpenAIUsage
		if u.TotalTokens < 0 || u.PromptTokens < 0 || u.CompletionTokens < 0 || u.InputTokens < 0 || u.OutputTokens < 0 {
			return 0, false
		}
		if u.TotalTokens > 0 {
			parts = []int{u.TotalTokens}
		} else {
			parts = []int{max(u.PromptTokens, u.InputTokens), max(u.CompletionTokens, u.OutputTokens)}
		}
	default:
		return 0, false
	}
	total := 0
	for _, value := range parts {
		if value < 0 || value > 2147483647-total {
			return 0, false
		}
		total += value
	}
	return total, total > 0
}

// CaptureResponsesMetricsUsage retains a provider snapshot before local token
// estimation. Native Responses deliberately need not create a billing sidecar.
func CaptureResponsesMetricsUsage(info *relaycommon.RelayInfo, usage *dto.Usage) {
	if usage == nil || !model_setting.IsChannelUsageMetricsEnabled() {
		return
	}
	info.ChannelMetricsUsage = dto.CloneBillingUsage(usage.BillingUsage)
	if info.ChannelMetricsUsage == nil {
		info.ChannelMetricsUsage = dto.NewOpenAIResponsesBillingUsage(usage)
	}
}
