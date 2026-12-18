package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/ali"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelMetricsUseFinalUpstreamUsageWithoutChangingResponse(t *testing.T) {
	server := miniredis.RunT(t)
	oldClient, oldRedis := common.RDB, common.RedisEnabled
	global := model_setting.GetGlobalSettings()
	oldGlobal := *global
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	global.ChannelUsageMetricsEnabled = true
	service.InitHttpClient()
	t.Cleanup(func() {
		service.FlushBedrockActualUsage()
		_ = common.RDB.Close()
		common.RDB = oldClient
		common.RedisEnabled = oldRedis
		*global = oldGlobal
	})
	for i, tc := range []struct {
		name, body, contentType string
		stream                  bool
		tokens                  string
		incomplete              bool
		status                  int
		mode                    int
		format                  types.RelayFormat
		channelType             int
		apiType                 int
		azureFinal              *dto.Usage
		metricsOff              bool
		redisOff                bool
		repeat                  int
	}{
		{name: "OpenAI", body: `{"id":"chat-1","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":80}}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "Azure SSE cumulative usage", body: "data: {\"id\":\"chat-1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"chat-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120}}\n\ndata: [DONE]\n\n", contentType: "text/event-stream", stream: true, tokens: "120", status: 200},
		{name: "missing usage never uses estimated billing", body: `{"id":"chat-1","choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}]}`, contentType: "application/json", tokens: "0", incomplete: true, status: 200},
		{name: "Azure cancelled background uses final provider usage", mode: relayconstant.RelayModeResponses, azureFinal: &dto.Usage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120}, body: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0,\"total_tokens\":10}}}\n\n", stream: true, contentType: "text/event-stream", tokens: "120", status: 200},

		{name: "native Responses JSON", mode: relayconstant.RelayModeResponses, format: types.RelayFormatOpenAIResponses, body: `{"id":"resp-1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "native Responses SSE", mode: relayconstant.RelayModeResponses, format: types.RelayFormatOpenAIResponses, body: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"total_tokens\":120}}}\n\n", stream: true, contentType: "text/event-stream", tokens: "120", status: 200},
		{name: "Anthropic cache tokens", apiType: constant.APITypeAnthropic, channelType: constant.ChannelTypeAnthropic, format: types.RelayFormatClaude, body: `{"id":"msg-1","type":"message","role":"assistant","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":80,"cache_creation_input_tokens":20}}`, contentType: "application/json", tokens: "115", status: 200},
		{name: "Gemini thought and cache tokens", apiType: constant.APITypeGemini, channelType: constant.ChannelTypeGemini, mode: relayconstant.RelayModeGemini, format: types.RelayFormatGemini, body: `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":20,"thoughtsTokenCount":30,"totalTokenCount":150,"cachedContentTokenCount":80}}`, contentType: "application/json", tokens: "150", status: 200},
		{name: "Gemini prompt-only metadata keeps actual input before estimation", apiType: constant.APITypeGemini, channelType: constant.ChannelTypeGemini, mode: relayconstant.RelayModeGemini, format: types.RelayFormatGemini, body: `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"totalTokenCount":100}}`, contentType: "application/json", tokens: "100", incomplete: true, status: 200},
		{name: "Gemini SSE prompt-only metadata keeps actual input", apiType: constant.APITypeGemini, channelType: constant.ChannelTypeGemini, mode: relayconstant.RelayModeGemini, format: types.RelayFormatGemini, body: "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hello\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":100,\"totalTokenCount\":100}}\n\n", stream: true, contentType: "text/event-stream", tokens: "100", incomplete: true, status: 200},
		{name: "image JSON actual usage", mode: relayconstant.RelayModeImagesGenerations, body: `{"data":[{"url":"https://example.test/hello.png"}],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "image JSON converted to SSE actual usage", mode: relayconstant.RelayModeImagesGenerations, stream: true, body: `{"data":[{"url":"https://example.test/hello.png"}],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "image SSE actual usage", mode: relayconstant.RelayModeImagesGenerations, stream: true, body: "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"hello\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"total_tokens\":120}}\n\ndata: [DONE]\n\n", contentType: "text/event-stream", tokens: "120", status: 200},
		{name: "image missing usage stays unknown", mode: relayconstant.RelayModeImagesGenerations, body: `{"data":[{"url":"https://example.test/hello.png"}]}`, contentType: "application/json", tokens: "0", incomplete: true, status: 200},
		{name: "STT actual usage", mode: relayconstant.RelayModeAudioTranscription, body: `{"text":"hello","usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "STT missing usage stays unknown", mode: relayconstant.RelayModeAudioTranscription, body: `{"text":"hello"}`, contentType: "application/json", tokens: "0", incomplete: true, status: 200},
		{name: "TTS SSE actual usage", mode: relayconstant.RelayModeAudioSpeech, stream: true, body: "data: {\"type\":\"speech.audio.done\",\"audio\":\"hello\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"total_tokens\":120}}\n\ndata: [DONE]\n\n", contentType: "text/event-stream", tokens: "120", status: 200},
		{name: "TTS SSE missing usage stays unknown", mode: relayconstant.RelayModeAudioSpeech, stream: true, body: "data: {\"type\":\"speech.audio.delta\",\"audio\":\"hello\"}\n\ndata: [DONE]\n\n", contentType: "text/event-stream", tokens: "0", incomplete: true, status: 200},
		{name: "TTS SSE cumulative usage counted once", mode: relayconstant.RelayModeAudioSpeech, stream: true, body: "data: {\"type\":\"speech.audio.delta\",\"audio\":\"hello\",\"usage\":{\"input_tokens\":100,\"output_tokens\":5,\"total_tokens\":105}}\n\ndata: {\"type\":\"speech.audio.done\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"total_tokens\":120}}\n\ndata: [DONE]\n\n", contentType: "text/event-stream", tokens: "120", status: 200},
		{name: "STT disabled leaves response intact", metricsOff: true, mode: relayconstant.RelayModeAudioTranscription, body: `{"text":"hello","usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "rerank provider usage", mode: relayconstant.RelayModeRerank, body: `{"results":[{"index":0,"relevance_score":0.9,"document":"hello"}],"usage":{"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "Ali rerank provider usage", apiType: constant.APITypeAli, channelType: constant.ChannelTypeAli, mode: relayconstant.RelayModeRerank, body: `{"output":{"results":[{"index":0,"relevance_score":0.9,"document":"hello"}]},"usage":{"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "Ali rerank missing usage stays unknown", apiType: constant.APITypeAli, channelType: constant.ChannelTypeAli, mode: relayconstant.RelayModeRerank, body: `{"output":{"results":[{"index":0,"relevance_score":0.9,"document":"hello"}]}}`, contentType: "application/json", tokens: "0", incomplete: true, status: 200},
		{name: "rerank missing usage stays unknown", mode: relayconstant.RelayModeRerank, body: `{"results":[{"index":0,"relevance_score":0.9,"document":"hello"}]}`, contentType: "application/json", tokens: "0", incomplete: true, status: 200},
		{name: "Xinference rerank estimate is not actual usage", channelType: constant.ChannelTypeXinference, mode: relayconstant.RelayModeRerank, body: `{"results":[{"index":0,"relevance_score":0.9,"document":"hello"}]}`, contentType: "application/json", tokens: "0", incomplete: true, status: 200},
		{name: "rerank disabled leaves response intact", metricsOff: true, mode: relayconstant.RelayModeRerank, body: `{"results":[{"index":0,"relevance_score":0.9,"document":"hello"}],"usage":{"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "metrics disabled leaves response intact", metricsOff: true, body: `{"id":"chat-1","choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "Redis disabled leaves response intact", redisOff: true, body: `{"id":"chat-1","choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "120", status: 200},
		{name: "repeated attempts each counted once", repeat: 2, body: `{"id":"chat-1","choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`, contentType: "application/json", tokens: "240", status: 200},
		{name: "upstream error counts actual attempt", body: `{"error":{"message":"busy"}}`, contentType: "application/json", tokens: "0", incomplete: true, status: 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			global.ChannelUsageMetricsEnabled = !tc.metricsOff
			common.RedisEnabled = !tc.redisOff
			t.Cleanup(func() { global.ChannelUsageMetricsEnabled = true; common.RedisEnabled = true })
			channelID := 810 + i
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			channelType := constant.ChannelTypeOpenAI
			if tc.stream {
				channelType = constant.ChannelTypeAzure
			}
			if tc.channelType != 0 {
				channelType = tc.channelType
			}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channelID, ChannelType: channelType, UpstreamModelName: "gpt-4o"}, RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions, IsStream: tc.stream, DisablePing: true}
			if tc.mode != 0 {
				info.RelayMode = tc.mode
			}
			if channelType == constant.ChannelTypeXinference {
				info.SetEstimatePromptTokens(999)
				info.RerankerInfo = &relaycommon.RerankerInfo{ReturnDocuments: true}
			}
			info.AzureBackgroundFinalUsage = tc.azureFinal
			if tc.format != "" {
				info.RelayFormat = tc.format
			}
			var adaptor channel.Adaptor = &openai.Adaptor{}
			if tc.apiType == constant.APITypeAnthropic {
				adaptor = &claude.Adaptor{}
			}
			if tc.apiType == constant.APITypeGemini {
				adaptor = &gemini.Adaptor{}
			}
			if tc.apiType == constant.APITypeAli {
				adaptor = &ali.Adaptor{}
			}
			adaptor.Init(info)
			for range max(tc.repeat, 1) {
				req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, upstream.URL, strings.NewReader(`{}`))
				require.NoError(t, err)
				response, err := channel.DoRequest(c, req, info)
				require.NoError(t, err)
				if tc.status == 200 {
					_, apiErr := doChannelResponse(adaptor, c, response, info)
					require.Nil(t, apiErr)
				} else {
					require.NoError(t, response.Body.Close())
				}
			}
			service.FlushBedrockActualUsage()
			key := "bedrock:actual-usage:v1:{" + strconv.Itoa(channelID) + "}"
			if tc.metricsOff || tc.redisOff {
				assert.False(t, server.Exists(key))
				assert.Contains(t, recorder.Body.String(), "hello")
				return
			}
			assert.Equal(t, strconv.Itoa(max(tc.repeat, 1)), server.HGet(key, "rpm"))
			assert.Equal(t, tc.tokens, server.HGet(key, "tpm"))
			if tc.incomplete {
				assert.NotEqual(t, "0", server.HGet(key, "unknown"))
			} else {
				assert.Equal(t, "0", server.HGet(key, "unknown"))
			}
			if tc.status == 200 {
				assert.Contains(t, recorder.Body.String(), "hello")
			}
		})
	}
}

func TestChannelMetricsMarkAbnormalStreamsIncomplete(t *testing.T) {
	server := miniredis.RunT(t)
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	global := model_setting.GetGlobalSettings()
	oldMetrics := global.ChannelUsageMetricsEnabled
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	global.ChannelUsageMetricsEnabled = true
	t.Cleanup(func() {
		service.FlushBedrockActualUsage()
		require.NoError(t, common.RDB.Close())
		common.RDB = oldClient
		common.RedisEnabled = oldEnabled
		global.ChannelUsageMetricsEnabled = oldMetrics
	})
	for i, tc := range []struct {
		name     string
		end      relaycommon.StreamEndReason
		failed   bool
		complete bool
		limited  bool
	}{
		{name: "protocol failure without scanner error", end: relaycommon.StreamEndReasonDone, failed: true},
		{name: "timeout without scanner error", end: relaycommon.StreamEndReasonTimeout},
		{name: "client disconnect without error entry", end: relaycommon.StreamEndReasonClientGone},
		{name: "required terminal missing", end: relaycommon.StreamEndReasonEOF},
		{name: "completed stream remains exact", end: relaycommon.StreamEndReasonDone, complete: true},
		{name: "output limit terminal can report complete usage", end: relaycommon.StreamEndReasonDone, limited: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := relaycommon.NewStreamStatus()
			status.RequireTerminal()
			status.SetEndReason(tc.end, nil)
			if tc.failed {
				status.MarkFailed("upstream_error", "server_error", 502)
			}
			if tc.complete {
				status.MarkCompleted()
			}
			if tc.limited {
				status.MarkIncomplete("max_output_tokens")
			}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 900 + i}, StreamStatus: status}
			recordChannelResponseUsage(info, &dto.Usage{BillingUsage: dto.NewOpenAIResponsesBillingUsage(&dto.Usage{TotalTokens: 120})})
			service.FlushBedrockActualUsage()
			key := "bedrock:actual-usage:v1:{" + strconv.Itoa(info.ChannelId) + "}"
			assert.Equal(t, "120", server.HGet(key, "tpm"), "known tokens remain visible")
			if tc.complete || tc.limited {
				assert.Equal(t, "0", server.HGet(key, "unknown"), "terminal usage remains exact even when generation hit its output limit")
			} else {
				assert.NotEqual(t, "0", server.HGet(key, "unknown"), "an abnormal stream cannot promise complete token totals")
			}
		})
	}
}

func TestChannelUsageMetricsGateSeparatesAwsMantleAndGlobalSwitches(t *testing.T) {
	global := model_setting.GetGlobalSettings()
	old := *global
	t.Cleanup(func() { *global = old })
	tests := []struct {
		name        string
		all, aws    bool
		channelType int
		apiType     dto.AwsApiType
		want        bool
	}{
		{name: "AWS Bedrock skips generic response collector", aws: true, channelType: constant.ChannelTypeAws, apiType: dto.AwsApiTypeInvokeModel},
		{name: "AWS Bedrock skips generic response collector", all: true, channelType: constant.ChannelTypeAws, apiType: dto.AwsApiTypeInvokeModel},
		{name: "AWS Mantle uses AWS switch", aws: true, channelType: constant.ChannelTypeAws, apiType: dto.AwsApiTypeMantle, want: true},
		{name: "AWS Mantle is included in all-channel switch", all: true, channelType: constant.ChannelTypeAws, apiType: dto.AwsApiTypeMantle, want: true},
		{name: "other providers use all-channel switch", all: true, channelType: constant.ChannelTypeOpenAI, want: true},
		{name: "AWS switch does not collect non-AWS", aws: true, channelType: constant.ChannelTypeOpenAI},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			global.ChannelUsageMetricsEnabled = tc.all
			global.AwsUsageMetricsEnabled = tc.aws
			assert.Equal(t, tc.want, collectChannelUsageMetrics(tc.channelType, tc.apiType))
		})
	}
}

// The session handler already records each terminal response, so its aggregate
// return value must not be treated as another HTTP request with missing usage.
type realtimeMetricsResponseAdaptor struct {
	channel.Adaptor
}

func (realtimeMetricsResponseAdaptor) DoResponse(_ *gin.Context, _ *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	service.RecordChannelActualAttempt(info.ChannelId, info.ChannelType)
	service.RecordChannelActualUsage(info.ChannelId, dto.NewOpenAIResponsesBillingUsage(&dto.Usage{TotalTokens: 120}))
	return &dto.RealtimeUsage{TotalTokens: 120}, nil
}

func TestRealtimeSessionReturnDoesNotMarkCompleteMetricsUnknown(t *testing.T) {
	server := miniredis.RunT(t)
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	global := model_setting.GetGlobalSettings()
	oldMetrics := global.ChannelUsageMetricsEnabled
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled = true
	global.ChannelUsageMetricsEnabled = true
	t.Cleanup(func() {
		service.FlushBedrockActualUsage()
		require.NoError(t, common.RDB.Close())
		common.RDB = oldClient
		common.RedisEnabled = oldEnabled
		global.ChannelUsageMetricsEnabled = oldMetrics
	})
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 950, ChannelType: constant.ChannelTypeOpenAI}, RelayMode: relayconstant.RelayModeRealtime}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	usage, apiErr := doChannelResponse(realtimeMetricsResponseAdaptor{}, c, nil, info)
	require.Nil(t, apiErr)
	assert.Equal(t, 120, usage.(*dto.RealtimeUsage).TotalTokens)
	service.FlushBedrockActualUsage()
	key := "bedrock:actual-usage:v1:{950}"
	assert.Equal(t, "1", server.HGet(key, "rpm"))
	assert.Equal(t, "120", server.HGet(key, "tpm"))
	assert.Equal(t, "0", server.HGet(key, "unknown"))
}

// A failed upstream body must still be closed so its transport can release the
// connection even when parsing never starts.
type channelMetricsReadFailureBody struct {
	closed bool
}

func (*channelMetricsReadFailureBody) Read([]byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}

func (body *channelMetricsReadFailureBody) Close() error {
	body.closed = true
	return nil
}

func TestRerankReadFailureClosesUpstreamBody(t *testing.T) {
	for _, tc := range []struct {
		name    string
		adaptor channel.Adaptor
	}{
		{name: "OpenAI compatible", adaptor: &openai.Adaptor{}},
		{name: "Ali", adaptor: &ali.Adaptor{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &channelMetricsReadFailureBody{}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, RelayMode: relayconstant.RelayModeRerank}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			_, apiErr := tc.adaptor.DoResponse(c, &http.Response{StatusCode: http.StatusOK, Body: body}, info)
			require.NotNil(t, apiErr)
			assert.True(t, body.closed, "failed reads must not leak the upstream response body")
		})
	}
}
