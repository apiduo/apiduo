package controller

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// RejectPlaygroundAccessToken rejects dashboard access tokens in Playground, matching controller.Playground.
func RejectPlaygroundAccessToken(c *gin.Context) {
	newAPIError := types.NewError(fmt.Errorf("%s", i18n.T(c, i18n.MsgRelayAccessTokenUnsupported)), types.ErrorCodeAccessDenied, types.ErrOptionWithSkipRetry())
	c.AbortWithStatusJSON(newAPIError.StatusCode, gin.H{
		"error": newAPIError.ToOpenAIError(common.UpstreamAddresses(c)...),
	})
}

// preparePlaygroundContractRelay mirrors setupPlaygroundRelay AFTER channel selection:
// it creates the session-scoped temporary token with the resolved UsingGroup so token-group
// context and retry group match the channel that was actually selected.
func preparePlaygroundContractRelay(c *gin.Context, format types.RelayFormat) *types.NewAPIError {
	if c.GetBool("use_access_token") {
		return types.NewError(fmt.Errorf("%s", i18n.T(c, i18n.MsgRelayAccessTokenUnsupported)), types.ErrorCodeAccessDenied, types.ErrOptionWithSkipRetry())
	}
	relayInfo, err := relaycommon.GenRelayInfo(c, format, nil, nil)
	if err != nil {
		return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	userId := c.GetInt("id")
	userCache, err := model.GetUserCache(userId)
	if err != nil {
		return types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	userCache.WriteContext(c)
	group := relayInfo.UsingGroup
	if group == "" {
		group = userCache.Group
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	}
	tempToken := &model.Token{
		UserId: userId,
		Name:   fmt.Sprintf("playground-%s", group),
		Group:  group,
	}
	_ = middleware.SetupContextForToken(c, tempToken)
	return nil
}

// PlaygroundContractSync dispatches /pg/contract/sync requests onto the exact
// production relay format and protocol bridge selected by the rewritten northbound URL.Path.
// Channel selection and plugin pinning already ran in Distribute with the rewritten URL.Path;
// plugin-pinned responses/images go through RelayTaskPluginEndpoint (including sync bridge).
func PlaygroundContractSync(c *gin.Context) {
	path := c.Request.URL.Path
	format := types.RelayFormatOpenAI
	switch path {
	case "/v1/chat/completions", "/v1/completions":
		format = types.RelayFormatOpenAI
	case "/v1/messages":
		format = types.RelayFormatClaude
	case "/v1/responses":
		format = types.RelayFormatOpenAIResponses
	case "/v1/embeddings":
		format = types.RelayFormatEmbedding
	case "/v1/rerank":
		format = types.RelayFormatRerank
	case "/v1/audio/speech":
		format = types.RelayFormatOpenAIAudio
	case "/v1/images/generations", "/v1/images/edits":
		format = types.RelayFormatOpenAIImage
	case "/v1/tools/search", "/v1/tools/fetch":
		format = types.RelayFormatDeepSeekTools
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "Unsupported contract path", "type": "invalid_request_error"}})
		return
	}

	if newAPIError := preparePlaygroundContractRelay(c, format); newAPIError != nil {
		c.JSON(newAPIError.StatusCode, gin.H{"error": newAPIError.ToOpenAIError(common.UpstreamAddresses(c)...)})
		return
	}

	switch path {
	case "/v1/chat/completions", "/v1/completions":
		// Official controller.Playground relays chat completions via Relay(c, types.RelayFormatOpenAI).
		Relay(c, types.RelayFormatOpenAI)
	case "/v1/messages":
		Relay(c, types.RelayFormatClaude)
	case "/v1/responses":
		controllerRelayTaskPluginEndpointWrapper(c, func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	case "/v1/embeddings":
		Relay(c, types.RelayFormatEmbedding)
	case "/v1/rerank":
		Relay(c, types.RelayFormatRerank)
	case "/v1/audio/speech":
		c.Set("relay_mode", relayconstant.RelayModeAudioSpeech)
		Relay(c, types.RelayFormatOpenAIAudio)
	case "/v1/images/generations":
		controllerRelayTaskPluginEndpointWrapper(c, func(c *gin.Context) {
			c.Set("relay_mode", relayconstant.RelayModeImagesGenerations)
			Relay(c, types.RelayFormatOpenAIImage)
		})
	case "/v1/images/edits":
		controllerRelayTaskPluginEndpointWrapper(c, func(c *gin.Context) {
			c.Set("relay_mode", relayconstant.RelayModeImagesEdits)
			Relay(c, types.RelayFormatOpenAIImage)
		})
	case "/v1/tools/search", "/v1/tools/fetch":
		Relay(c, types.RelayFormatDeepSeekTools)
	}
}

var controllerRelayTaskPluginEndpointWrapper = RelayTaskPluginEndpoint
