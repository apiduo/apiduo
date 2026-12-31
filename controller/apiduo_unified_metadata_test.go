package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnifiedModelCatalogEndpointAndMigration(t *testing.T) {
	for _, dialect := range contractTestDatabases {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env)
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			require.NoError(t, model.EnsureModelContractSchema())
			t.Cleanup(model.InvalidatePricingCache)

			// Seed a test model + channel ability so GetModelCatalog and GetPricing include it.
			modelName := "catalog-test-seedream"
			require.NoError(t, model.DB.Create(&model.Model{
				ModelName: modelName, Status: 1, NameRule: model.NameRuleExact, Description: "test image model",
				InputModalities: "text", OutputModalities: "image", Icon: "",
			}).Error)

			// Insert a channel with mapping to a plugin-declared model so plugin facts flow.
			mapping, _ := json.Marshal(map[string]string{modelName: "doubao-seedream-5-0-flash-260915"})
			ch := &model.Channel{
				Name: "catalog-test-ch", Type: constant.ChannelTypeVolcEngine, Status: common.ChannelStatusEnabled,
				Key: "sk-test-placeholder", Models: modelName, Group: "default", ModelMapping: common.GetPointer(string(mapping)),
			}
			require.NoError(t, model.DB.Create(ch).Error)
			require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: modelName, ChannelId: ch.Id, Enabled: true}).Error)
			model.InvalidatePricingCache()
			model.RefreshPricing()

			// Register route directly on a fresh router (public middleware path).
			pub := gin.New()
			pub.GET("/api/apiduo/model-catalog", GetPublicModelCatalog)

			// 1. Anonymous public catalog with Cache-Control and ETag + 304.
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
			model.InvalidatePricingCache()
			model.RefreshPricing()
			w := httptest.NewRecorder()
			pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apiduo/model-catalog", nil))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, "private, max-age=0, must-revalidate", w.Header().Get("Cache-Control"))
			etag := w.Header().Get("ETag")
			require.NotEmpty(t, etag)
			body := parseJSONMap(t, w.Body.Bytes())
			assert.Equal(t, "1.1", body["schema_version"])
			assert.NotEmpty(t, body["catalog_revision"])
			items, _ := body["items"].([]any)
			require.NotEmpty(t, items)

			// Find our test model and verify plugin facts tightened size and image.max_items.
			var found map[string]any
			for _, raw := range items {
				m := raw.(map[string]any)
				if m["model_name"] == modelName {
					found = m
					break
				}
			}
			require.NotNil(t, found, "test model missing from model-catalog")
			assert.Equal(t, "model", found["kind"])
			ops := found["operations"].([]any)
			require.NotEmpty(t, ops)
			op0 := ops[0].(map[string]any)
			assert.Equal(t, "images.generate", op0["operation"])
			params := op0["params"].(map[string]any)
			imageParam := params["image"].(map[string]any)
			assert.EqualValues(t, 10, imageParam["max_items"])
			assert.Equal(t, "facts", imageParam["source"])
			sizeParam := params["size"].(map[string]any)
			assert.Contains(t, sizeParam["enum"], "1K")
			assert.Equal(t, true, sizeParam["enum_open"])

			// 304 on matching If-None-Match.
			w304 := httptest.NewRecorder()
			req304 := httptest.NewRequest(http.MethodGet, "/api/apiduo/model-catalog", nil)
			req304.Header.Set("If-None-Match", etag)
			pub.ServeHTTP(w304, req304)
			assert.Equal(t, http.StatusNotModified, w304.Code)
			assert.Empty(t, w304.Body.String())

			// ?fields=summary omits params tree; ?name= filters to one model.
			wSum := httptest.NewRecorder()
			pub.ServeHTTP(wSum, httptest.NewRequest(http.MethodGet, "/api/apiduo/model-catalog?fields=summary&name="+modelName, nil))
			sumBody := parseJSONMap(t, wSum.Body.Bytes())
			sumItems := sumBody["items"].([]any)
			require.Len(t, sumItems, 1)
			sumOp := sumItems[0].(map[string]any)["operations"].([]any)[0].(map[string]any)
			_, hasParams := sumOp["params"]
			assert.False(t, hasParams)
			_, hasOpsSummary := sumOp["operation"]
			assert.True(t, hasOpsSummary)

			// 2. Authoring metadata-health + migration Preview/Apply.
			migrateRouter := gin.New()
			migrateRouter.POST("/preview", PreviewModelMetadataMigration)
			migrateRouter.POST("/apply", ApplyModelMetadataMigration)
			migrateRouter.GET("/health", GetModelAuthoringGaps)

			// Health view returns buckets.
			wh := httptest.NewRecorder()
			migrateRouter.ServeHTTP(wh, httptest.NewRequest(http.MethodGet, "/health?view=metadata-health&limit=20", nil))
			require.Equal(t, http.StatusOK, wh.Code, wh.Body.String())
			health := parseJSONMap(t, wh.Body.Bytes())["data"].(map[string]any)
			assert.NotNil(t, health["buckets"])

			// Save an MCP profile reader? Migration handles nil reader safely (no MCP profiles in test DB) and returns 200.
			wp := httptest.NewRecorder()
			migrateRouter.ServeHTTP(wp, httptest.NewRequest(http.MethodPost, "/preview", strings.NewReader(`{"models":["`+modelName+`"]}`)))
			require.Equal(t, http.StatusOK, wp.Code, wp.Body.String())

			// Direct Apply with stale expected_revision returns 409 with zero applied.
			wa := httptest.NewRecorder()
			// Model exists; get model id from model-catalog? Use GetModelContract list via admin contract GET.
			mObj, mErr := model.GetModelByName(modelName)
			require.NoError(t, mErr)
			payload := `{"items":[{"model_id":` + intToString(mObj.Id) + `,"template":"images.generate@1","delta":{"params":{"image":{"max_items":3}}},"expected_revision":99}]}`
			migrateRouter.ServeHTTP(wa, httptest.NewRequest(http.MethodPost, "/apply", strings.NewReader(payload)))
			assert.Equal(t, http.StatusConflict, wa.Code, wa.Body.String())

			// Correct expected_revision=0 applies and saves the contract, then pricing reflects it.
			wa2 := httptest.NewRecorder()
			payload2 := `{"items":[{"model_id":` + intToString(mObj.Id) + `,"template":"images.generate@1","delta":{"params":{"image":{"max_items":3}}},"expected_revision":0}]}`
			migrateRouter.ServeHTTP(wa2, httptest.NewRequest(http.MethodPost, "/apply", strings.NewReader(payload2)))
			require.Equal(t, http.StatusOK, wa2.Code, wa2.Body.String())
			res2 := parseJSONMap(t, wa2.Body.Bytes())["data"].(map[string]any)
			assert.EqualValues(t, 1, res2["count"])

			// Kind=tool template non-inference check: create kind=tool model with image-generation endpoint and verify candidates exclude images.generate.
			tool := model.Model{ModelName: "catalog-test-tool", Status: 1, NameRule: model.NameRuleExact, Kind: "tool", Endpoints: `{"image-generation":"/v1/images/generations"}`}
			require.NoError(t, model.DB.Create(&tool).Error)
			toolView := tool.ContractOperations(nil)
			for _, op := range toolView.Operations {
				assert.NotEqual(t, "images.generate", op.Operation, "kind=tool must not get template-derived images.generate")
			}

			// audio.speech derivation key works for speech-only models and NOT for multimodal audio models.
			ttsModel := model.Model{ModelName: "tts-speech-demo", Kind: "model", OutputModalities: "audio"}
			ttsOps := ttsModel.ContractCandidates(model.ContractEndpointEvidence{})
			hasTTS := false
			for _, c := range ttsOps {
				if c.Operation == "audio.speech" {
					hasTTS = true
				}
			}
			assert.True(t, hasTTS, "speech output model should derive audio.speech")

			omni := model.Model{ModelName: "qwen3.5-omni-plus", Kind: "model", InputModalities: "text,audio", OutputModalities: "text,audio"}
			omniTypes := omni.ContractEndpointTypes([]constant.EndpointType{"openai"})
			omniOps := omni.ContractCandidates(ContractEndpointEvidenceWithTypes(omniTypes))
			for _, c := range omniOps {
				assert.NotEqual(t, "audio.speech", c.Operation, "multimodal text+audio model must not derive TTS")
			}
		})
	}
}

func parseJSONMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, common.Unmarshal(b, &m))
	return m
}

func intToString(n int) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(jsonNumber(n)), ".0", ""), " ", ""))
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func ContractEndpointEvidenceWithTypes(types []string) model.ContractEndpointEvidence {
	eps := make([]constant.EndpointType, 0, len(types))
	for _, t := range types {
		eps = append(eps, constant.EndpointType(t))
	}
	return model.ContractEndpointEvidence{SupportedTypes: eps}
}

func TestMigrationAtomicRollbackEmptyItemsAndContractPathWhitelist(t *testing.T) {
	for _, dialect := range contractTestDatabases {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env)
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, model.EnsureModelContractSchema())
			t.Cleanup(model.InvalidatePricingCache)

			// Two concrete models with valid chat contracts or none.
			m1 := &model.Model{ModelName: "mig-m1-" + dialect.kind, Status: 1, NameRule: model.NameRuleExact}
			m2 := &model.Model{ModelName: "mig-m2-" + dialect.kind, Status: 1, NameRule: model.NameRuleExact}
			require.NoError(t, db.Create(m1).Error)
			require.NoError(t, db.Create(m2).Error)

			r := gin.New()
			r.POST("/apply", ApplyModelMetadataMigration)
			r.POST("/preview", PreviewModelMetadataMigration)

			// 1. Empty items returns 400 (never 500 / nil-error panic).
			wEmpty := httptest.NewRecorder()
			r.ServeHTTP(wEmpty, httptest.NewRequest(http.MethodPost, "/apply", bytes.NewBufferString(`{"items":[]}`)))
			assert.Equal(t, http.StatusBadRequest, wEmpty.Code)

			// 2. Batch with item 1 valid and item 2 conflicting must write NOTHING (atomic rollback).
			payload := `{"items":[{"model_id":` + strconv.Itoa(m1.Id) + `,"template":"tools.search@1","delta":{"params":{"count":{"max":5}}},"expected_revision":0},` +
				`{"model_id":` + strconv.Itoa(m2.Id) + `,"template":"tools.search@1","delta":{"params":{"count":{"max":5}}},"expected_revision":99}]}`
			wConflict := httptest.NewRecorder()
			r.ServeHTTP(wConflict, httptest.NewRequest(http.MethodPost, "/apply", bytes.NewBufferString(payload)))
			assert.Equal(t, http.StatusConflict, wConflict.Code, wConflict.Body.String())
			c1, err := model.GetModelContract(m1.Id)
			assert.NoError(t, err)
			assert.Nil(t, c1, "item 1 must NOT be written when item 2 conflicts")

			// 3. Valid batch returns rollback_items with post-commit revisions.
			okPayload := `{"items":[{"model_id":` + strconv.Itoa(m1.Id) + `,"template":"tools.search@1","delta":{"params":{"count":{"max":5}}},"expected_revision":0}]}`
			wOK := httptest.NewRecorder()
			r.ServeHTTP(wOK, httptest.NewRequest(http.MethodPost, "/apply", bytes.NewBufferString(okPayload)))
			require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
			var body struct {
				Data struct {
					Count         int              `json:"count"`
					RollbackItems []map[string]any `json:"rollback_items"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(wOK.Body.Bytes(), &body))
			assert.Equal(t, 1, body.Data.Count)
			require.Len(t, body.Data.RollbackItems, 1)
			assert.EqualValues(t, 1, body.Data.RollbackItems[0]["expected_revision"])

			// Preview explicit clean or non-clean model returns it in items (not silently dropped).
			wPV := httptest.NewRecorder()
			r.ServeHTTP(wPV, httptest.NewRequest(http.MethodPost, "/preview", bytes.NewBufferString(`{"models":["`+m1.ModelName+`"]}`)))
			require.Equal(t, http.StatusOK, wPV.Code)
			assert.Contains(t, wPV.Body.String(), m1.ModelName)
		})
	}
}

func TestModelCatalogIdentitySecurityAndETagIsolation(t *testing.T) {
	dialect := contractTestDatabases[0] // sqlite sufficient for token/cache logic
	db := modelManagementDB(t, dialect.kind, "")
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}))
	t.Cleanup(model.InvalidatePricingCache)

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	// Create a normal user and a banned user with tokens.
	normal := &model.User{Username: "mc-normal", AffCode: "mc-aff-1", Password: "x", Status: common.UserStatusEnabled, Group: "default", Quota: 1000}
	banned := &model.User{Username: "mc-banned", AffCode: "mc-aff-2", Password: "x", Status: common.UserStatusDisabled, Group: "default", Quota: 1000}
	vipUser := &model.User{Username: "mc-vip", AffCode: "mc-aff-3", Password: "x", Status: common.UserStatusEnabled, Group: "vip", Quota: 1000}
	require.NoError(t, db.Create(normal).Error)
	require.NoError(t, db.Create(banned).Error)
	require.NoError(t, db.Create(vipUser).Error)

	mkToken := func(name, key, group string, uid int) {
		tok := &model.Token{UserId: uid, Name: name, Key: key, Status: common.TokenStatusEnabled, UnlimitedQuota: true, Group: group}
		require.NoError(t, db.Create(tok).Error)
	}
	mkToken("ok", "mckey-ok", "", normal.Id)
	mkToken("banned-tok", "mckey-banned", "", banned.Id)
	mkToken("bad-group", "mckey-badgrp", "admin-secret-group", normal.Id)
	mkToken("vip-tok", "mckey-vip", "vip", vipUser.Id)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/apiduo/model-catalog", GetPublicModelCatalog)

	get := func(auth, ifNoneMatch string) (int, string) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/apiduo/model-catalog", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		r.ServeHTTP(w, req)
		return w.Code, w.Header().Get("ETag")
	}

	// 1. Banned user's otherwise-enabled token rejected (401).
	code, _ := get("Bearer sk-mckey-banned", "")
	assert.Equal(t, http.StatusUnauthorized, code, "banned user token must not access identity-scoped catalog")

	// 2. Token with group outside user's usable groups must be rejected (never silently widened to all groups).
	code, _ = get("Bearer sk-mckey-badgrp", "")
	assert.Equal(t, http.StatusUnauthorized, code, "unauthorized token group must be rejected")

	// 3. VIP identity and default identity get different ETags, and cross-identity If-None-Match does NOT return 304.
	codeD, etagDefault := get("Bearer sk-mckey-ok", "")
	codeV, etagVIP := get("Bearer sk-mckey-vip", "")
	assert.Equal(t, http.StatusOK, codeD)
	assert.Equal(t, http.StatusOK, codeV)
	assert.NotEqual(t, etagDefault, etagVIP, "different group viewers must have distinct ETags")

	wCross := httptest.NewRecorder()
	reqCross := httptest.NewRequest(http.MethodGet, "/api/apiduo/model-catalog", nil)
	reqCross.Header.Set("Authorization", "Bearer sk-mckey-ok")
	reqCross.Header.Set("If-None-Match", etagVIP)
	r.ServeHTTP(wCross, reqCross)
	assert.Equal(t, http.StatusOK, wCross.Code, "If-None-Match from another identity must not return 304")

	// Same identity with matching ETag returns 304.
	code304, _ := get("Bearer sk-mckey-ok", etagDefault)
	assert.Equal(t, http.StatusNotModified, code304)
}

func TestModelCatalogHidesRetiredModelsAndReturnsEmptyArrayNotNull(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	require.NoError(t, model.EnsureModelContractSchema())
	t.Cleanup(model.InvalidatePricingCache)

	name := "mc-retired-hidden-test"
	require.NoError(t, db.Create(&model.Model{ModelName: name, Status: 1, NameRule: model.NameRuleExact, SunsetDate: "2000-01-01"}).Error)
	ch := &model.Channel{Name: "mc-retired-ch", Type: 1, Status: common.ChannelStatusEnabled, Key: "sk-x", Models: name, Group: "default"}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: name, ChannelId: ch.Id, Enabled: true}).Error)
	model.InvalidatePricingCache()
	model.RefreshPricing()

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/apiduo/model-catalog", GetPublicModelCatalog)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apiduo/model-catalog?name="+name, nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := parseJSONMap(t, w.Body.Bytes())
	rawItems, exists := body["items"]
	require.True(t, exists, "items key must exist")
	items, isSlice := rawItems.([]any)
	require.True(t, isSlice, "items must be a JSON array, not null: %T", rawItems)
	assert.Empty(t, items, "retired/pending models hidden from /api/pricing must also be hidden from model-catalog")
	_, hasViewer := body["viewer"]
	assert.False(t, hasViewer, "anonymous viewer must not emit viewer block")
}

func TestMigrationDBErrorNotSwallowedAndHealthBucketsConsistent(t *testing.T) {
	// Health buckets consistency on isolated sqlite.
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, model.EnsureModelContractSchema())
	t.Cleanup(model.InvalidatePricingCache)

	m := &model.Model{ModelName: "health-bucket-test-model", Status: 1, NameRule: model.NameRuleExact, Kind: "model", Endpoints: `["openai"]`}
	require.NoError(t, db.Create(m).Error)
	rep := model.MetadataHealthScan("", 50, 0)
	sumBuckets := 0
	for _, k := range []string{"ready", "needs_facts", "needs_review", "misclassified"} {
		sumBuckets += rep.Buckets[k]
	}
	assert.Equal(t, len(rep.Buckets), 4, "only the four canonical buckets must be reported")
	assert.Equal(t, sumBuckets, rep.Total, "buckets sum must equal report Total (no double counting)")
	for _, item := range rep.Items {
		b := item["bucket"].(string)
		assert.Contains(t, []string{"ready", "needs_facts", "needs_review", "misclassified"}, b)
	}

	// Closed DB handle -> ApplyMetadataMigration must return non-nil err (controller -> 500), never err=nil.
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	_, conflicts, validation, _, applyErr := model.ApplyMetadataMigration([]model.MetadataMigrationApplyItem{
		{ModelID: m.Id, Template: "chat.completions@1", Delta: map[string]any{}, ExpectedRevision: 0},
	})
	assert.Error(t, applyErr, "infrastructure/DB failures must be returned as error, not swallowed")
	assert.Empty(t, conflicts)
	assert.Empty(t, validation)
}
