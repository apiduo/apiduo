package router

import (
	"context"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// RegisterPlaygroundContractRoutes registers the contract-driven Playground route
// group (/pg/contract/*). Registered from router/main.go inside the existing
// APIDUO:ark-task-alias marker block (0 new upstream blocks).
//
// Design rule: a contract Playground route differs from its northbound production
// counterpart ONLY in credential type (browser session instead of sk- token). Channel
// selection, plugin protocol pinning, sync bridge, rate limiting and relay handlers
// run on the exact same middleware/handler chain as production.
func RegisterPlaygroundContractRoutes(router *gin.Engine) {
	base := router.Group("/pg/contract")
	base.Use(middleware.RouteTag("relay"), middleware.SystemPerformanceCheck(), middleware.UserAuth(), playgroundContractSession())

	// Synchronous northbound operations. Reuses production plugin protocol chains
	// (RouteTaskPluginEndpoint / PinTaskPluginEndpoint + RelayTaskPluginEndpoint) and
	// ModelRequestRateLimit so plugin-claimed models and type-8001 sync bridge behave identically.
	base.POST("/sync",
		playgroundTargetPathRewrite(),
		playgroundSyncRateLimit(),
		playgroundSyncEndpointPin(),
		playgroundSyncPrepare(),
		middleware.Distribute(),
		controller.PlaygroundContractSync,
	)

	// Asynchronous image submit (same chain as POST endpoint.AsyncImageSubmitPath, minus TokenAuth)
	// and poll (same controller, ownership checked by user id from session).
	base.POST("/async-images",
		playgroundAsyncImagePathRewrite(),
		ApiduoTaskActionHeaderBridge(),
		middleware.ModelRequestRateLimit(),
		middleware.Distribute(),
		controller.RelayTask,
	)
	base.GET("/async-images/:task_id", controller.ApiduoImageAsyncTaskFetch)

	// Ark-shaped video tasks (mirrors apiduoArkSubmitHandlers, minus TokenAuth).
	base.POST("/ark-tasks", append([]gin.HandlerFunc{playgroundArkPathRewrite()}, apiduoContractArkChain()...)...)
	base.GET("/ark-tasks/:task_id", controller.ApiduoArkTaskFetch)

	// Gemini native path-template entry (model_selector == "path").
	// Verb, model and operation_contracts are strictly verified before rewriting;
	// never routed through /pg/contract/sync.
	base.POST("/gemini/:model/:verb",
		playgroundGeminiPathRewrite(),
		middleware.ModelRequestRateLimit(),
		middleware.Distribute(),
		func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatGemini)
		},
	)
}

// playgroundContractSession runs AFTER UserAuth so it can read session identity,
// sets the /pg client path marker for IsPlayground (skipping token_id=0 quota deductions
// while wallet/subscription billing still runs normally), and mirrors UserAuth's group context.
func playgroundContractSession() gin.HandlerFunc {
	return func(c *gin.Context) {
		originalPath := c.Request.URL.Path
		ctx := context.WithValue(c.Request.Context(), constant.ApiduoClientPathKey{}, originalPath)
		c.Request = c.Request.WithContext(ctx)
		if c.GetBool("use_access_token") {
			controller.RejectPlaygroundAccessToken(c)
			return
		}
		userID := c.GetInt("id")
		userCache, err := model.GetUserCache(userID)
		if err != nil || userCache == nil {
			c.AbortWithStatusJSON(400, gin.H{
				"error": gin.H{"message": "Unable to load user context", "type": "new_api_error"},
			})
			return
		}
		userCache.WriteContext(c)
		// UserAuth already sets "group" (ContextKeyUsingGroup) to user.Group; make sure it is non-empty.
		usingGroup := userCache.Group
		if reqGroup := requestBodyGroup(c); reqGroup != "" {
			if !playgroundGroupAllowedForSession(userCache.Group, reqGroup) {
				c.AbortWithStatusJSON(403, gin.H{
					"error": gin.H{"message": "No permission to access this group", "type": "invalid_request_error", "code": "access_denied"},
				})
				return
			}
			usingGroup = reqGroup
		}
		common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, usingGroup)
		// Remove group from JSON body BEFORE plugin pinning and Distribute run, so plugin-originated
		// request validation / pinning sees the exact same body shape as production.
		if rawGroupPresent(c) {
			stripGroupFromRequestJSONBody(c)
		}
		c.Next()
	}
}

func isAllowedContractSyncPath(path string, method string) bool {
	if strings.ToUpper(method) != "POST" {
		return false
	}
	switch path {
	case "/v1/chat/completions", "/v1/messages", "/v1/responses", "/v1/completions",
		"/v1/embeddings", "/v1/rerank", "/v1/audio/speech", "/v1/images/generations",
		"/v1/images/edits", "/v1/tools/search", "/v1/tools/fetch":
		return true
	}
	return false
}

func playgroundTargetPathRewrite() gin.HandlerFunc {
	return func(c *gin.Context) {
		target := strings.TrimSpace(c.GetHeader("X-Apiduo-Contract-Path"))
		method := strings.ToUpper(strings.TrimSpace(c.GetHeader("X-Apiduo-Contract-Method")))
		if method == "" {
			method = "POST"
		}
		if !isAllowedContractSyncPath(target, method) {
			c.AbortWithStatusJSON(400, gin.H{
				"error": gin.H{"code": "contract_path_not_allowed", "message": "Unsupported contract target path for Playground", "type": "invalid_request_error"},
			})
			return
		}
		routingName := contractRoutingNameForPath(target)
		modelName := requestBodyModel(c)
		if routingName != "" {
			// model_selector == "none" (tools.search / tools.fetch): body model is NOT required and
			// must not be sent to upstream or rejected by ValidateParams (MODEL_FORBIDDEN).
			// Ownership check looks up the contract on the model that declared it (body model if given,
			// or the endpoint's routing/billing model e.g. deepseek-search).
			lookupModel := modelName
			if lookupModel == "" {
				lookupModel = routingName
			}
			if !playgroundContractPathLookup(lookupModel, method, target) {
				c.AbortWithStatusJSON(400, gin.H{
					"error": gin.H{"code": "contract_path_not_declared", "message": "Target path is not declared by this model's operation_contracts", "type": "invalid_request_error"},
				})
				return
			}
			if modelName != "" {
				stripModelFromRequestJSONBody(c)
			}
		} else {
			if modelName == "" {
				c.AbortWithStatusJSON(400, gin.H{
					"error": gin.H{"code": "model_required", "message": "Request body must include model for contract routing", "type": "invalid_request_error"},
				})
				return
			}
			if !playgroundContractPathLookup(modelName, method, target) {
				c.AbortWithStatusJSON(400, gin.H{
					"error": gin.H{"code": "contract_path_not_declared", "message": "Target path is not declared by this model's operation_contracts", "type": "invalid_request_error"},
				})
				return
			}
		}
		c.Request.URL.Path = target
		c.Request.URL.RawPath = ""
		c.Request.URL.RawQuery = ""
		c.Request.RequestURI = target
		// Non-image JSON requests carry their group (if any) in body; Distribute handles it.
		// Tools endpoints (tools.search/fetch) have model_selector="none": their routing model
		// is bound by pkg/endpoint in Distribute, and the contract does not accept body model.
		c.Next()
	}
}

func playgroundSyncRateLimit() gin.HandlerFunc {
	return middleware.ModelRequestRateLimit()
}

// playgroundSyncEndpointPin mirrors production routing: /v1/responses uses RouteTaskPluginEndpoint
// (the OpenAI Responses host protocol chain); /v1/images/generations and /v1/images/edits use
// RouteTaskPluginEndpoint so plugin-claimed models reach their protocol bridge and type-8001 sync bridge
// reaches RelayTaskPluginEndpoint (ApiduoSyncBridgeServe).
func playgroundSyncEndpointPin() gin.HandlerFunc {
	routePin := middleware.RouteTaskPluginEndpoint()
	return func(c *gin.Context) {
		switch c.Request.URL.Path {
		case "/v1/responses", "/v1/images/generations", "/v1/images/edits":
			routePin(c)
		default:
			// Matches production relayV1Router (httpRouter) which goes straight to Distribute.
			c.Next()
		}
	}
}

func playgroundSyncPrepare() gin.HandlerFunc {
	prepare := middleware.PrepareTaskPluginEndpoint()
	return func(c *gin.Context) {
		switch c.Request.URL.Path {
		case "/v1/responses", "/v1/images/generations", "/v1/images/edits":
			prepare(c)
		default:
			c.Next()
		}
	}
}

func playgroundAsyncImagePathRewrite() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Do not touch ApiduoClientPathKey: playgroundContractSession already set it to /pg/contract/async-images
		// (keeping isPlaygroundRequest=true and IsPlayground=true). apiduoFilterRequestPath resolves async from clientPath.
		c.Request.Header.Set("X-Apiduo-Task-Action", constant.TaskActionImageGeneration)
		c.Set("task_action", constant.TaskActionImageGeneration)
		c.Request.URL.Path = endpoint.AsyncImageSubmitPath
		c.Request.URL.RawPath = ""
		c.Request.RequestURI = c.Request.URL.Path
		c.Next()
	}
}

func playgroundArkPathRewrite() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Reject callback_url like production Ark route before plugin pinning.
		if apiduoArkRejectCallbackURL(c, "") {
			return
		}
		target := apiduoArkRelayRootPath // "/v1/contents/generations/tasks"
		c.Request.URL.Path = target
		c.Request.URL.RawPath = ""
		c.Request.RequestURI = target
		c.Next()
	}
}

func playgroundGeminiPathRewrite() gin.HandlerFunc {
	return func(c *gin.Context) {
		modelName := strings.TrimSpace(c.Param("model"))
		rawVerb := strings.TrimPrefix(strings.TrimSpace(c.Param("verb")), ":")
		if rawVerb == "" {
			rawVerb = "generateContent"
		}
		if rawVerb != "generateContent" && rawVerb != "streamGenerateContent" {
			c.AbortWithStatusJSON(400, gin.H{
				"error": gin.H{"code": "gemini_verb_not_allowed", "message": "verb must be generateContent or streamGenerateContent", "type": "invalid_request_error"},
			})
			return
		}
		if !validGeminiModelSegment(modelName) {
			c.AbortWithStatusJSON(400, gin.H{
				"error": gin.H{"code": "gemini_model_invalid", "message": "Invalid model segment", "type": "invalid_request_error"},
			})
			return
		}
		if bodyModel := requestBodyModel(c); bodyModel != "" && bodyModel != modelName {
			c.AbortWithStatusJSON(400, gin.H{
				"error": gin.H{"code": "model_mismatch", "message": "URL model does not match body model", "type": "invalid_request_error"},
			})
			return
		}
		if !modelHasGeminiContract(modelName) {
			c.AbortWithStatusJSON(400, gin.H{
				"error": gin.H{"code": "contract_path_not_declared", "message": "Model has no declared gemini.generate contract", "type": "invalid_request_error"},
			})
			return
		}

		verb := rawVerb
		if strings.EqualFold(c.Query("alt"), "sse") {
			verb = "streamGenerateContent"
			c.Request.URL.RawQuery = "alt=sse"
		} else {
			c.Request.URL.RawQuery = ""
		}
		fullPath := "/v1beta/models/" + modelName + ":" + verb
		c.Request.URL.Path = fullPath
		c.Request.URL.RawPath = ""
		c.Request.RequestURI = c.Request.URL.RequestURI()
		// Params for handlers that inspect :path (upstream Relay extracts model from URL.Path).
		c.Set("relay_mode", relayconstant.RelayModeGemini)
		c.Next()
	}
}

func modelHasGeminiContract(modelName string) bool {
	for _, p := range model.GetPricing() {
		if p.ModelName != modelName {
			continue
		}
		for _, c := range p.OperationContracts {
			if c.Operation == "gemini.generate" {
				return true
			}
		}
		return false
	}
	return false
}

func apiduoContractArkChain() []gin.HandlerFunc {
	return []gin.HandlerFunc{
		ApiduoArkCallbackGuard(),
		middleware.PinTaskPluginEndpoint(),
		middleware.TaskPluginEndpointOnly(middleware.ModelRequestRateLimit()),
		middleware.PrepareTaskPluginEndpoint(),
		middleware.Distribute(),
		func(c *gin.Context) {
			controller.RelayTaskPluginEndpoint(c, controller.RelayTask)
		},
	}
}

// requestBodyModel peeks model from cached body storage via an independent read
// (never closes the wire body and never leaves the shared storage cursor mid-read).
func requestBodyModel(c *gin.Context) string {
	ct := strings.ToLower(c.Request.Header.Get("Content-Type"))
	if strings.Contains(ct, "multipart/form-data") {
		if form, err := common.ParseMultipartFormReusable(c); err == nil && form != nil {
			if vals := form.Value["model"]; len(vals) > 0 {
				return strings.TrimSpace(vals[0])
			}
		}
		return ""
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return ""
	}
	raw, err := storage.Bytes()
	if err != nil || len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := common.Unmarshal(raw, &m); err != nil {
		return ""
	}
	name, _ := m["model"].(string)
	return strings.TrimSpace(name)
}

var playgroundContractPathLookup = modelContractServesPath

func modelContractServesPath(modelName, method, path string) bool {
	for _, p := range model.GetPricing() {
		if p.ModelName != modelName {
			continue
		}
		for _, c := range p.OperationContracts {
			m := c.Method
			if m == "" {
				m = "POST"
			}
			if strings.EqualFold(m, method) && strings.TrimRight(c.Path, "/") == strings.TrimRight(path, "/") {
				return true
			}
		}
		return false
	}
	return false
}

func validGeminiModelSegment(s string) bool {
	if s == "" || len(s) > 128 || strings.Contains(s, "..") || strings.TrimSpace(s) != s {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.' {
			continue
		}
		return false
	}
	return true
}

func requestBodyGroup(c *gin.Context) string {
	if !strings.Contains(strings.ToLower(c.Request.Header.Get("Content-Type")), "application/json") {
		return ""
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return ""
	}
	raw, err := storage.Bytes()
	if err != nil || len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if common.Unmarshal(raw, &m) != nil {
		return ""
	}
	g, _ := m["group"].(string)
	return strings.TrimSpace(g)
}

func rawGroupPresent(c *gin.Context) bool {
	return requestBodyGroup(c) != ""
}

func playgroundGroupAllowedForSession(userGroup, group string) bool {
	if !service.GroupInUserUsableGroups(userGroup, group) {
		return false
	}
	if group == "auto" {
		return true
	}
	if ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
		return ratio > 0
	}
	ratio, _ := ratio_setting.GetGroupRatioSetting().GroupRatio.Get(group)
	return ratio > 0
}

func stripGroupFromRequestJSONBody(c *gin.Context) {
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return
	}
	raw, err := storage.Bytes()
	if err != nil || len(raw) == 0 {
		return
	}
	var m map[string]any
	if common.Unmarshal(raw, &m) != nil {
		return
	}
	delete(m, "group")
	clean, err := common.Marshal(m)
	if err != nil {
		return
	}
	if stored, err := common.CreateBodyStorage(clean); err == nil {
		if reader, rerr := stored.NewReader(); rerr == nil {
			common.CleanupBodyStorage(c)
			c.Set(common.KeyBodyStorage, stored)
			c.Set(common.KeyRequestBody, nil)
			c.Request.Body = reader
			c.Request.ContentLength = stored.Size()
			c.Request.GetBody = stored.NewReader
			return
		}
		_ = stored.Close()
	}
}

// contractRoutingNameForPath returns the fixed routing model for model_selector="none" endpoints.
func contractRoutingNameForPath(path string) string {
	if spec, ok := endpoint.Match(http.MethodPost, path); ok {
		return spec.Model
	}
	return ""
}

func stripModelFromRequestJSONBody(c *gin.Context) {
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return
	}
	raw, err := storage.Bytes()
	if err != nil || len(raw) == 0 {
		return
	}
	var m map[string]any
	if common.Unmarshal(raw, &m) != nil {
		return
	}
	delete(m, "model")
	clean, err := common.Marshal(m)
	if err != nil {
		return
	}
	if stored, err := common.CreateBodyStorage(clean); err == nil {
		if reader, rerr := stored.NewReader(); rerr == nil {
			common.CleanupBodyStorage(c)
			c.Set(common.KeyBodyStorage, stored)
			c.Set(common.KeyRequestBody, nil)
			c.Request.Body = reader
			c.Request.ContentLength = stored.Size()
			c.Request.GetBody = stored.NewReader
			return
		}
		_ = stored.Close()
	}
}
