package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupCodingPlanAuthTest 走真实 InitDB 路径（options 查询依赖 initCol 设置的列引用），
// 与 controller 的订阅测试同一套路，每个测试用独立 sqlite 文件。
func setupCodingPlanAuthTest(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousSQLite := common.IsMasterNode, common.SQLitePath
	previousRedis, previousMemory := common.RedisEnabled, common.MemoryCacheEnabled
	previousOptions := common.OptionMap

	common.IsMasterNode = false
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	common.OptionMap = map[string]string{}
	common.SQLitePath = filepath.Join(t.TempDir(), "coding-plan-auth.db")
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")

	require.NoError(t, model.InitDB())
	db := model.DB
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Option{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.CodingPlanToken{}, &model.AuditOutbox{}, &model.CodingPlanSeat{},
		&model.Token{},
		&model.Log{},
	))

	t.Cleanup(func() {
		common.OptionMap = previousOptions
		common.IsMasterNode, common.SQLitePath = previousMaster, previousSQLite
		common.RedisEnabled, common.MemoryCacheEnabled = previousRedis, previousMemory
		common.SetDatabaseTypes(previousMain, previousLog)
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		model.DB, model.LOG_DB = previousDB, previousLogDB
	})
}

type codingPlanAuthFixture struct {
	user  *model.User
	sub   *model.UserSubscription
	token *model.CodingPlanToken
	key   string
}

func seedCodingPlanAuthFixture(t *testing.T, protocols []string) codingPlanAuthFixture {
	t.Helper()
	user := &model.User{
		Username:    "coding-token-user",
		Password:    "password-placeholder",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     "coding-plan-auth-aff",
		AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(user).Error)

	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:                 user.Id,
		PlanId:                 1,
		AmountTotal:            1000,
		AmountUsed:             0,
		StartTime:              now - 60,
		EndTime:                now + 3600,
		Status:                 "active",
		AllowWalletOverflow:    false,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList(protocols),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(sub).Error)

	token, key, err := model.CreateCodingPlanToken(user.Id, sub.Id, 0, "Laptop", 0, nil)
	require.NoError(t, err)
	return codingPlanAuthFixture{user: user, sub: sub, token: token, key: key}
}

func codingPlanAuthEngine() *gin.Engine {
	engine := gin.New()
	engine.Use(TokenAuth())
	handler := func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"user_id":              c.GetInt("id"),
			"token_id":             c.GetInt("token_id"),
			"coding_plan_token_id": c.GetInt(model.CodingPlanTokenContextKey),
			"coding_plan_seat_id":  c.GetInt(model.CodingPlanSeatContextKey),
			"token_name":           c.GetString("token_name"),
			"using_group":          common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
			"token_group":          common.GetContextKeyString(c, constant.ContextKeyTokenGroup),
		})
	}
	engine.POST("/v1/messages", handler)
	engine.POST("/v1/responses", handler)
	engine.POST("/v1/chat/completions", handler)
	engine.POST("/v1/embeddings", handler)
	engine.POST("/v1/images/generations", handler)
	engine.POST("/v1/images/edits", handler)
	engine.POST("/v1/audio/speech", handler)
	engine.GET("/v1/models", handler)
	engine.GET("/v1/models/:model", handler)
	engine.GET("/v1beta/models", handler)
	engine.GET("/v1beta/openai/models", handler)
	engine.POST("/v1/models", handler)
	engine.GET("/v1/realtime", handler)
	return engine
}

func postCodingPlanAuth(engine *gin.Engine, path, key string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, nil)
	request.Header.Set("Authorization", "Bearer "+key)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func getCodingPlanAuth(engine *gin.Engine, path, key string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Authorization", "Bearer "+key)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func codingPlanAuthErrorCode(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body), recorder.Body.String())
	return body.Error.Code
}

func TestCodingPlanTokenAuthAcceptsValidToken(t *testing.T) {
	setupCodingPlanAuthTest(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	fixture := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
	engine := codingPlanAuthEngine()

	for _, path := range codingplan.AllProtocols {
		recorder := postCodingPlanAuth(engine, path, fixture.key)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		assert.EqualValues(t, fixture.user.Id, body["user_id"])
		// 通用 token_id 不携带 Coding 令牌 id：两张表同号会串扣普通令牌、串读日志。
		assert.EqualValues(t, 0, body["token_id"])
		assert.EqualValues(t, fixture.token.Id, body["coding_plan_token_id"])
		assert.Equal(t, "Laptop", body["token_name"])
		assert.Equal(t, "coding", body["using_group"])
		assert.Equal(t, "coding", body["token_group"])
	}
}

func TestCodingPlanTokenAuthRejectsInvalidStates(t *testing.T) {
	setupCodingPlanAuthTest(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	fixture := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
	engine := codingPlanAuthEngine()

	t.Run("unknown token is 401", func(t *testing.T) {
		recorder := postCodingPlanAuth(engine, "/v1/messages", "sk-coding-does-not-exist")
		assert.Equal(t, http.StatusUnauthorized, recorder.Code)
		assert.Equal(t, codingplan.CodeTokenInvalid, codingPlanAuthErrorCode(t, recorder))
	})

	t.Run("revoked token is 403", func(t *testing.T) {
		_, err := model.RevokeCodingPlanToken(fixture.user.Id, fixture.token.Id)
		require.NoError(t, err)
		recorder := postCodingPlanAuth(engine, "/v1/messages", fixture.key)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, codingplan.CodeTokenRevoked, codingPlanAuthErrorCode(t, recorder))
	})

	t.Run("suspended token is rejected until resumed", func(t *testing.T) {
		setupCodingPlanAuthTest(t)
		require.NoError(t, model.SetCodingPlanEnabled(true))
		local := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
		suspended := model.CodingPlanTokenStatusSuspended
		_, err := model.UpdateCodingPlanToken(local.user.Id, local.token.Id, model.CodingPlanTokenPatch{Status: &suspended})
		require.NoError(t, err)
		recorder := postCodingPlanAuth(engine, "/v1/messages", local.key)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, codingplan.CodeTokenRevoked, codingPlanAuthErrorCode(t, recorder))

		active := model.CodingPlanTokenStatusActive
		_, err = model.UpdateCodingPlanToken(local.user.Id, local.token.Id, model.CodingPlanTokenPatch{Status: &active})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, postCodingPlanAuth(engine, "/v1/messages", local.key).Code)
	})

	t.Run("expired token is 403", func(t *testing.T) {
		setupCodingPlanAuthTest(t)
		require.NoError(t, model.SetCodingPlanEnabled(true))
		local := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
		require.NoError(t, model.DB.Model(&model.CodingPlanToken{}).Where("id = ?", local.token.Id).
			Update("expires_at", common.GetTimestamp()-10).Error)
		recorder := postCodingPlanAuth(engine, "/v1/messages", local.key)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, codingplan.CodeTokenExpired, codingPlanAuthErrorCode(t, recorder))
	})

	t.Run("disabled coding plan switch is 403", func(t *testing.T) {
		setupCodingPlanAuthTest(t)
		local := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
		require.NoError(t, model.SetCodingPlanEnabled(false))
		recorder := postCodingPlanAuth(engine, "/v1/messages", local.key)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, codingplan.CodePlanDisabled, codingPlanAuthErrorCode(t, recorder))
	})

	t.Run("expired subscription is 403", func(t *testing.T) {
		setupCodingPlanAuthTest(t)
		require.NoError(t, model.SetCodingPlanEnabled(true))
		local := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
		require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", local.sub.Id).
			Update("end_time", common.GetTimestamp()-10).Error)
		recorder := postCodingPlanAuth(engine, "/v1/messages", local.key)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, codingplan.CodeSubscriptionExpired, codingPlanAuthErrorCode(t, recorder))
	})

	t.Run("missing or non-coding subscription is 403", func(t *testing.T) {
		setupCodingPlanAuthTest(t)
		require.NoError(t, model.SetCodingPlanEnabled(true))
		local := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
		require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", local.sub.Id).
			Update("coding_enabled", false).Error)
		recorder := postCodingPlanAuth(engine, "/v1/messages", local.key)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, codingplan.CodeSubscriptionMissing, codingPlanAuthErrorCode(t, recorder))
	})

	t.Run("protocol follows the model: every gateway relay path authenticates", func(t *testing.T) {
		setupCodingPlanAuthTest(t)
		require.NoError(t, model.SetCodingPlanEnabled(true))
		local := seedCodingPlanAuthFixture(t, []string{"/v1/messages"})
		for _, path := range []string{
			"/v1/messages", "/v1/responses", "/v1/chat/completions",
			"/v1/embeddings", "/v1/images/generations", "/v1/images/edits",
			"/v1/audio/speech",
		} {
			recorder := postCodingPlanAuth(engine, path, local.key)
			require.Equal(t, http.StatusOK, recorder.Code, path, recorder.Body.String())
		}
	})

	t.Run("legacy token protocol narrowing no longer blocks gateway paths", func(t *testing.T) {
		setupCodingPlanAuthTest(t)
		require.NoError(t, model.SetCodingPlanEnabled(true))
		local := seedCodingPlanAuthFixture(t, []string{"/v1/messages"})
		narrowed := []string{"/v1/messages"}
		_, err := model.UpdateCodingPlanToken(local.user.Id, local.token.Id, model.CodingPlanTokenPatch{Protocols: &narrowed})
		require.NoError(t, err)
		for _, path := range []string{"/v1/messages", "/v1/responses", "/v1/embeddings"} {
			recorder := postCodingPlanAuth(engine, path, local.key)
			require.Equal(t, http.StatusOK, recorder.Code, path, recorder.Body.String())
		}
	})

	t.Run("ordinary api keys do not enter the coding branch", func(t *testing.T) {
		recorder := postCodingPlanAuth(engine, "/v1/messages", "sk-ordinary-key")
		assert.Equal(t, http.StatusUnauthorized, recorder.Code)
		assert.NotEqual(t, codingplan.CodeTokenInvalid, codingPlanAuthErrorCode(t, recorder))
	})
}

func TestCodingPlanTokenAuthAllowsModelDiscovery(t *testing.T) {
	setupCodingPlanAuthTest(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	fixture := seedCodingPlanAuthFixture(t, []string{codingplan.ProtocolMessages})
	engine := codingPlanAuthEngine()

	for _, path := range []string{"/v1/models", "/v1/models/claude-sonnet-4-5", "/v1beta/models", "/v1beta/openai/models"} {
		recorder := getCodingPlanAuth(engine, path, fixture.key)
		require.Equal(t, http.StatusOK, recorder.Code, path)
		var body map[string]any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body), path)
		assert.EqualValues(t, fixture.user.Id, body["user_id"], path)
		assert.Equal(t, "coding", body["using_group"], path)
	}

	t.Run("model discovery and non-coding endpoints authenticate alike", func(t *testing.T) {
		for _, request := range []struct{ method, path string }{
			{http.MethodPost, "/v1/models"},
			{http.MethodPost, "/v1/responses"},
			{http.MethodPost, "/v1/embeddings"},
			{http.MethodPost, "/v1/images/generations"},
		} {
			var recorder *httptest.ResponseRecorder
			if request.method == http.MethodGet {
				recorder = getCodingPlanAuth(engine, request.path, fixture.key)
			} else {
				recorder = postCodingPlanAuth(engine, request.path, fixture.key)
			}
			require.Equal(t, http.StatusOK, recorder.Code, request.path, recorder.Body.String())
		}
	})

	t.Run("discovery still enforces token and plan state", func(t *testing.T) {
		require.NoError(t, model.SetCodingPlanEnabled(false))
		recorder := getCodingPlanAuth(engine, "/v1/models", fixture.key)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, codingplan.CodePlanDisabled, codingPlanAuthErrorCode(t, recorder))
	})
}

func TestEnforceCodingPlanModelGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sub := &model.UserSubscription{
		CodingEnabled:       true,
		CodingModelPrefixes: model.EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
	}

	newContext := func() (*gin.Context, *httptest.ResponseRecorder) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		return c, recorder
	}

	t.Run("non-coding requests pass through", func(t *testing.T) {
		c, _ := newContext()
		assert.True(t, enforceCodingPlanModelGate(c, "gpt-5"))
	})

	t.Run("empty model name is left to downstream validation", func(t *testing.T) {
		c, _ := newContext()
		c.Set(model.CodingPlanSubscriptionContextKey, sub)
		assert.True(t, enforceCodingPlanModelGate(c, "  "))
	})

	t.Run("whitelist hit is case-insensitive", func(t *testing.T) {
		c, _ := newContext()
		c.Set(model.CodingPlanSubscriptionContextKey, sub)
		assert.True(t, enforceCodingPlanModelGate(c, " Claude-Sonnet-4-5 "))
		assert.True(t, enforceCodingPlanModelGate(c, "codex-mini"))
	})

	t.Run("whitelist miss is 403 with stable code", func(t *testing.T) {
		c, recorder := newContext()
		c.Set(model.CodingPlanSubscriptionContextKey, sub)
		assert.False(t, enforceCodingPlanModelGate(c, "gpt-5"))
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		assert.Equal(t, codingplan.CodeModelNotAllowed, body.Error.Code)
	})
}

// TestCodingPlanModelGateMergesCurrentCommonPrefixes 验证请求准入的模型白名单同样
// 包含后台当前通用前缀：存量订阅快照不含的新通用前缀无需重刷快照即可放行。
func TestCodingPlanModelGateMergesCurrentCommonPrefixes(t *testing.T) {
	setupCodingPlanAuthTest(t)
	_, err := model.SetCodingPlanCommonModelPrefixes([]string{"glm-5*"})
	require.NoError(t, err)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	ctx.Set(model.CodingPlanSubscriptionContextKey, &model.UserSubscription{
		CodingEnabled:       true,
		CodingModelPrefixes: model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
	})

	assert.Nil(t, CodingPlanModelAccessError(ctx, "glm-5-4"), "后台新增通用前缀对存量订阅快照自动生效")
	assert.Nil(t, CodingPlanModelAccessError(ctx, "claude-sonnet-4-5"), "快照原有前缀继续生效")
	assert.NotNil(t, CodingPlanModelAccessError(ctx, "gpt-5"), "两者都未命中的模型仍被拒绝")
}

func TestCodingPlanTokenAuthMidjourneyPathSegments(t *testing.T) {
	for _, path := range []string{"/mj/submit/imagine", "/fast/mj/image/x", "/slow/mj/task/x/fetch"} {
		assert.True(t, isMidjourneyPath(path), path)
	}
	for _, path := range []string{"/mj2/submit", "/fast/mjson", "/v1/models/mj", "/v1/tasks/mj/image"} {
		assert.False(t, isMidjourneyPath(path), path)
	}
	engine := gin.New()
	for _, prefix := range []string{"/mj", "/:mode/mj"} {
		engine.POST(prefix+"/submit/imagine", func(c *gin.Context) {
			assert.False(t, codingPlanDelegatedRouteAllowed(c))
			c.Status(http.StatusNoContent)
		})
	}
	for _, path := range []string{"/mj/submit/imagine", "/fast/mj/submit/imagine"} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		assert.Equal(t, http.StatusNoContent, w.Code)
	}
}

func TestCodingPlanTokenAuthRejectsRealtime(t *testing.T) {
	setupCodingPlanAuthTest(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	f := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
	engine := codingPlanAuthEngine()

	personal := getCodingPlanAuth(engine, "/v1/realtime", f.key)
	require.Equal(t, http.StatusForbidden, personal.Code)
	assert.Equal(t, codingplan.CodeScopeNotAllowed, codingPlanAuthErrorCode(t, personal))

	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", f.sub.Id).Update("coding_team_seats", 2).Error)
	seat, err := model.CreateCodingPlanSeat(f.user.Id, f.sub.Id, model.CodingPlanSeatCreate{Name: "Team", Kind: "personal"})
	require.NoError(t, err)
	_, seatKey, err := model.CreateCodingPlanToken(f.user.Id, f.sub.Id, seat.Id, "IDE", 0, nil)
	require.NoError(t, err)
	delegated := getCodingPlanAuth(engine, "/v1/realtime?model=gpt-4o-realtime-preview", seatKey)
	require.Equal(t, http.StatusForbidden, delegated.Code)
	assert.Equal(t, codingplan.CodeScopeNotAllowed, codingPlanAuthErrorCode(t, delegated))
}

func TestCodingPlanTokenAuthSeatState(t *testing.T) {
	setupCodingPlanAuthTest(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	f := seedCodingPlanAuthFixture(t, codingplan.AllProtocols)
	uid, id := f.user.Id, f.sub.Id
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", id).Update("coding_team_seats", 2).Error)
	engine := codingPlanAuthEngine()
	missing := postCodingPlanAuth(engine, "/v1/messages", f.key)
	require.Equal(t, http.StatusForbidden, missing.Code)
	assert.Equal(t, codingplan.CodeSeatDisabled, codingPlanAuthErrorCode(t, missing))
	seat, err := model.CreateCodingPlanSeat(uid, id, model.CodingPlanSeatCreate{Name: "Team", Kind: "personal"})
	require.NoError(t, err)
	token, key, err := model.CreateCodingPlanToken(uid, id, seat.Id, "IDE", 0, nil)
	require.NoError(t, err)
	check := func(available bool) {
		t.Helper()
		resp := postCodingPlanAuth(engine, "/v1/messages", key)
		if !available {
			require.Equal(t, http.StatusForbidden, resp.Code)
			assert.Equal(t, codingplan.CodeSeatDisabled, codingPlanAuthErrorCode(t, resp))
			return
		}
		require.Equal(t, http.StatusOK, resp.Code)
		var result map[string]any
		require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &result))
		assert.EqualValues(t, seat.Id, result["coding_plan_seat_id"])
		assert.EqualValues(t, token.Id, result["coding_plan_token_id"])
		assert.EqualValues(t, 0, result["token_id"])
	}
	check(true)
	_, err = model.SuspendCodingPlanSeat(uid, id, seat.Id)
	require.NoError(t, err)
	check(false)
	_, err = model.ResumeCodingPlanSeat(uid, id, seat.Id)
	require.NoError(t, err)
	check(true)
	require.NoError(t, model.DB.Model(&model.CodingPlanSeat{}).Where("id = ?", seat.Id).Update("user_subscription_id", id+1).Error)
	check(false)
	require.NoError(t, model.DB.Model(&model.CodingPlanSeat{}).Where("id = ?", seat.Id).Update("user_subscription_id", id).Error)
	_, err = model.ArchiveCodingPlanSeat(uid, id, seat.Id)
	require.NoError(t, err)
	check(false)
	require.NoError(t, model.DB.Delete(&model.CodingPlanSeat{}, seat.Id).Error)
	check(false)
}
