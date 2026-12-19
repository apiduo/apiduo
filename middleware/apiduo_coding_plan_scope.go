package middleware

import (
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
)

func RejectCodingPlanDelegatedScope() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetBool(model.CodingPlanDelegatedKeyContextKey) {
			abortCodingPlanAuth(c, http.StatusForbidden, codingplan.CodeScopeNotAllowed, "Coding Plan key is not allowed to access this resource")
			return
		}
		c.Next()
	}
}

// Match Gin templates, never client path prefixes. Native queries check all resolved tasks.
func codingPlanDelegatedRouteAllowed(c *gin.Context) bool {
	if _, pinned := c.Get(jsplugin.ContextKeyPinnedRoute); pinned {
		return true
	}
	path := c.FullPath()
	switch c.Request.Method {
	case http.MethodGet:
		switch path {
		case "/v1/models", "/v1/models/:model", "/v1beta/models", "/v1beta/openai/models", "/v1/responses", "/v1/realtime",
			"/v1/responses/:response_id",
			"/v1/tasks/:key", "/v1/tasks/:key/artifacts",
			"/v1/images/generations/:task_id", "/v1/video/generations/:task_id", "/v1/videos/:task_id",
			"/contents/generations/tasks/:task_id", "/v1/contents/generations/tasks/:task_id":
			return true
		}
		fallthrough
	case http.MethodHead:
		return path == "/v1/videos/:task_id/content" || path == "/v1/tasks/:key/artifacts/:artifact_key/content"
	case http.MethodPost:
		switch strings.TrimPrefix(path, "/:mode") {
		case "/v1/messages", "/v1/completions", "/v1/chat/completions", "/v1/responses", "/v1/responses/compact",
			"/v1/edits", "/v1/embeddings", "/v1/engines/:model/embeddings",
			"/v1/audio/transcriptions", "/v1/audio/translations", "/v1/audio/speech", "/v1/rerank",
			"/v1/models", "/v1/models/*path", "/v1beta/models/*path", "/v1/moderations",
			"/v1/images/generations", "/v1/images/edits", "/v1/images/variations", "/v1/images/generations/async",
			"/v1/alpha/search", "/v1/tools/search", "/v1/tools/fetch",
			"/v1/tasks/:key", "/v1/videos", "/v1/videos/:video_id/remix", "/v1/video/generations",
			"/contents/generations/tasks", "/v1/contents/generations/tasks",
			"/mj/submit/imagine", "/mj/submit/describe", "/mj/submit/edits",
			"/mj/submit/shorten", "/mj/submit/blend", "/mj/submit/upload-discord-images", "/mj/insight-face/swap":
			return true
		}
	}
	return false
}

func filterCodingPlanTasks(c *gin.Context, tasks []*model.Task) []*model.Task {
	if !c.GetBool(model.CodingPlanDelegatedKeyContextKey) {
		return tasks
	}
	return slices.DeleteFunc(tasks, func(t *model.Task) bool { return !model.CodingPlanDelegatedTaskAccessAllowed(c, t) })
}

// Alias routing runs before TokenAuth. An invisible task must reach the same fallback as an unknown ID.
func CodingPlanTaskRouteVisible(c *gin.Context, taskID string) bool {
	key, _ := authorizationToken(c.GetHeader("Authorization"))
	if key == "" || key == "midjourney-proxy" {
		key, _ = authorizationToken(c.GetHeader("mj-api-secret"))
	}
	if !model.IsCodingPlanTokenKey(key) {
		return true
	}
	token, err := model.GetCodingPlanTokenByHash(model.HashCodingPlanToken(key))
	if err != nil {
		return false
	}
	if token.SeatId == 0 {
		return true
	}
	var seat model.CodingPlanSeat
	if err := model.DB.Where("user_subscription_id = ?", token.UserSubscriptionId).First(&seat, token.SeatId).Error; err != nil {
		return false
	}
	if seat.Kind == model.CodingSeatKindLegacy {
		return true
	}
	task, ok, err := model.GetByTaskId(token.UserId, taskID)
	return err == nil && ok && task.PrivateData.CodingSeatId == token.SeatId
}
