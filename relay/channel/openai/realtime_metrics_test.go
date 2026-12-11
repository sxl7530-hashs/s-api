package openai

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealtimeMetricsPairResponsesAndMarkInterruptedUsage(t *testing.T) {
	server := miniredis.RunT(t)
	oldRedis, oldEnabled := common.RDB, common.RedisEnabled
	global := model_setting.GetGlobalSettings()
	oldSetting := global.ChannelUsageMetricsEnabled
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	global.ChannelUsageMetricsEnabled = true
	t.Cleanup(func() {
		service.FlushBedrockActualUsage()
		require.NoError(t, common.RDB.Close())
		common.RDB, common.RedisEnabled = oldRedis, oldEnabled
		global.ChannelUsageMetricsEnabled = oldSetting
	})

	tracker := newRealtimeMetricsUsageTracker(991)
	tracker.begin(constant.ChannelTypeOpenAI)
	tracker.begin(constant.ChannelTypeOpenAI)
	tracker.finish(&dto.RealtimeUsage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120})
	tracker.close()
	tracker.close()
	tracker.begin(constant.ChannelTypeOpenAI)
	tracker.finish(&dto.RealtimeUsage{TotalTokens: 999})
	service.FlushBedrockActualUsage()

	key := "bedrock:actual-usage:v1:{" + strconv.Itoa(991) + "}"
	assert.Equal(t, "2", server.HGet(key, "rpm"))
	assert.Equal(t, "120", server.HGet(key, "tpm"))
	assert.Equal(t, "1", server.HGet(key, "unknown"), "the response interrupted before its usage event remains incomplete")
}

func TestRealtimeMetricsIgnoreEventsAfterDisabledCollection(t *testing.T) {
	server := miniredis.RunT(t)
	oldRedis, oldEnabled := common.RDB, common.RedisEnabled
	global := model_setting.GetGlobalSettings()
	oldSetting := global.ChannelUsageMetricsEnabled
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	global.ChannelUsageMetricsEnabled = false
	t.Cleanup(func() {
		require.NoError(t, common.RDB.Close())
		common.RDB, common.RedisEnabled = oldRedis, oldEnabled
		global.ChannelUsageMetricsEnabled = oldSetting
	})

	tracker := newRealtimeMetricsUsageTracker(992)
	tracker.begin(constant.ChannelTypeOpenAI)
	tracker.finish(nil)
	service.FlushBedrockActualUsage()
	assert.Empty(t, server.Keys())

	global.ChannelUsageMetricsEnabled = true
	tracker.begin(constant.ChannelTypeOpenAI)
	tracker.finish(&dto.RealtimeUsage{TotalTokens: 120})
	tracker.close()
	service.FlushBedrockActualUsage()
	assert.Equal(t, "1", server.HGet("bedrock:actual-usage:v1:{992}", "rpm"), "enabling statistics must also affect an existing session")
	assert.Equal(t, "120", server.HGet("bedrock:actual-usage:v1:{992}", "tpm"))
}

func TestRealtimeMetricsRetireResponsesWhileCollectionIsDisabled(t *testing.T) {
	server := miniredis.RunT(t)
	oldRedis, oldEnabled := common.RDB, common.RedisEnabled
	global := model_setting.GetGlobalSettings()
	oldSetting := global.ChannelUsageMetricsEnabled
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	global.ChannelUsageMetricsEnabled = true
	t.Cleanup(func() {
		service.FlushBedrockActualUsage()
		require.NoError(t, common.RDB.Close())
		common.RDB, common.RedisEnabled = oldRedis, oldEnabled
		global.ChannelUsageMetricsEnabled = oldSetting
	})
	tracker := newRealtimeMetricsUsageTracker(993)
	tracker.begin(constant.ChannelTypeOpenAI)
	global.ChannelUsageMetricsEnabled = false
	tracker.finish(&dto.RealtimeUsage{TotalTokens: 120})
	global.ChannelUsageMetricsEnabled = true
	tracker.close()
	service.FlushBedrockActualUsage()
	key := "bedrock:actual-usage:v1:{993}"
	assert.Equal(t, "1", server.HGet(key, "rpm"))
	assert.Equal(t, "0", server.HGet(key, "unknown"), "a response finished while metrics were disabled must not become an interrupted response on close")
	assert.Equal(t, "0", server.HGet(key, "tpm"), "disabled collection does not record completion tokens")
}
