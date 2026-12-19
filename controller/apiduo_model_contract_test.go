package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const contractURL = "/api/apiduo/model-contracts"
const authoringURL = "/api/apiduo/model-authoring"

func contractTestRoutes(handlers ...gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	r.Use(handlers...)
	r.GET(contractURL+"/templates", GetModelContractTemplates)
	r.GET(contractURL, GetModelContract)
	r.POST(contractURL+"/preview", PreviewModelContract)
	r.PUT(contractURL+"/:modelId", PutModelContract)
	r.DELETE(contractURL+"/:modelId", DeleteModelContract)
	r.GET(authoringURL+"/gaps", GetModelAuthoringGaps)
	r.GET(authoringURL+"/guide", GetModelAuthoringGuide)
	r.GET("/api/models/schema", GetModelPatchSchema)
	r.GET("/api/pricing", GetPricing)
	r.POST("/api/models/upsert", UpsertModelMeta)
	r.POST("/api/models/batch", BatchPatchModelMeta)
	r.PATCH("/api/models/:id", PatchModelMeta)
	return r
}

func contractRequest(t *testing.T, r http.Handler, method, path, body string, status int, code string) gjson.Result {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	require.True(t, gjson.ValidBytes(w.Body.Bytes()), w.Body.String())
	result := gjson.Parse(w.Body.String())
	require.Equal(t, code == "", result.Get("success").Bool(), result.Raw)
	require.Equal(t, code, result.Get("code").String(), result.Raw)
	if code != "" {
		require.NotEmpty(t, result.Get("message").String())
		return result
	}
	require.True(t, result.Get("data").Exists())
	return result.Get("data")
}

func TestModelContractAuthoringAPI(t *testing.T) {
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env)
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			t.Cleanup(model.InvalidatePricingCache)
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			require.NoError(t, model.EnsureModelContractSchema())
			r := contractTestRoutes()
			const ep = `{"image-generation":"/v1/images/generations"}`
			rows := []model.Model{
				{ModelName: "demo/a", Status: 1, Endpoints: ep},
				{ModelName: "demo-b", Status: 1, Endpoints: `{"openai-video":"/v1/contents/generations/tasks"}`},
				{ModelName: "rule", Status: 1, Endpoints: ep, NameRule: model.NameRulePrefix},
				{ModelName: "alias", Status: 1, Endpoints: ep, AliasOf: "demo/a"},
				{ModelName: "hidden", Status: 0, Endpoints: ep},
				{ModelName: "other", Status: 1},
				{ModelName: "gone", Status: 1, Endpoints: ep},
			}
			for i := range rows {
				require.NoError(t, rows[i].Insert())
			}
			require.NoError(t, db.Delete(&rows[6]).Error)
			id := strconv.Itoa(rows[0].Id)
			path := contractURL + "/" + id
			templates := contractRequest(t, r, "GET", contractURL+"/templates", "", 200, "")
			assert.Len(t, templates.Get("templates").Array(), 4)
			assert.NotEmpty(t, templates.Get("templates.0.params.prompt.example").String())
			guide := contractRequest(t, r, "GET", authoringURL+"/guide", "", 200, "")
			assert.Len(t, guide.Get("workflow").Array(), 7)
			assert.Equal(t, "POST /api/models/upsert", guide.Get("endpoints.upsert_metadata").String())
			assert.Equal(t, "docs/apiduo/model-contracts.md", guide.Get("docs").String())
			schema := contractRequest(t, r, "GET", "/api/models/schema", "", 200, "")
			assert.JSONEq(t, guide.Get("workflow").Raw, schema.Get("workflow").Raw)
			assert.Equal(t, "POST "+contractURL+"/preview", schema.Get("contract.preview").String())
			assert.Contains(t, schema.Get("endpoints.batch").String(), "model_names")
			assert.Contains(t, schema.Get("endpoints.batch").String(), "dry_run")
			assert.Contains(t, schema.Get("endpoints.upsert").String(), "create_if_missing")
			assert.Equal(t, "same as PATCH /api/models/:id", schema.Get("limits.upsert_patch").String())
			v := contractRequest(t, r, "GET", contractURL+"?model_name=demo%2Fa", "", 200, "")
			assert.Equal(t, "null", v.Get("contract").Raw)
			assert.Equal(t, "template", v.Get("template_source").String())
			assert.Equal(t, "images.generate@1", v.Get("template_id").String())
			assert.Equal(t, "false", v.Get("outdated").Raw)
			assert.Equal(t, "false", v.Get("effective.params.n.required").Raw)
			assert.False(t, v.Get("effective.params.prompt.example").Exists())
			assert.Equal(t, "demo/a", v.Get("example.model").String())
			none := contractRequest(t, r, "GET", contractURL+"?model_name=other", "", 200, "")
			assert.Equal(t, "null", none.Get("contract").Raw)
			assert.Equal(t, "[]", none.Get("endpoint_types").Raw)
			assert.False(t, none.Get("effective").Exists())

			gaps := authoringURL + "/gaps"
			missing := contractRequest(t, r, "GET", gaps+"?limit=1&offset=1", "", 200, "")
			assert.EqualValues(t, 2, missing.Get("total").Int())
			assert.EqualValues(t, 1, missing.Get("offset").Int())
			assert.Equal(t, "demo-b", missing.Get("items.0.model_name").String())
			for _, filter := range []string{"images.generate", "images.generate@1"} {
				data := contractRequest(t, r, "GET", gaps+"?template="+filter, "", 200, "")
				assert.EqualValues(t, 1, data.Get("total").Int())
				assert.EqualValues(t, 50, data.Get("limit").Int())
				assert.Equal(t, "missing", data.Get("items.0.gaps.0.severity").String())
				assert.Equal(t, "0", data.Get("items.0.contract_revision").Raw)
				assert.JSONEq(t, `{"template":"images.generate@1","delta":{}}`, data.Get("items.0.suggested_request").Raw)
			}

			const invalid = `{"params":{"prompt":{"required":false}}}`
			const delta = `{"params":{"n":{"max":4}},"async":false}`
			preview := contractURL + "/preview"
			const body = `{"model_name":"demo/a","template":"images.generate@1","delta":`
			bad := contractRequest(t, r, "POST", preview, body+invalid+"}", 200, "")
			assert.Equal(t, "false", bad.Get("valid").Raw)
			assert.Equal(t, "REQUIRED_NOT_LOOSENABLE", bad.Get("errors.0.code").String())
			assert.Equal(t, "params.prompt.required", bad.Get("errors.0.field").String())
			assert.NotEmpty(t, bad.Get("errors.0.hint").String())
			issue := contractRequest(t, r, "POST", preview, body+`{"price":2}}`, 200, "")
			assert.Equal(t, "DELTA_UNKNOWN_FIELD", issue.Get("errors.0.code").String())
			valid := contractRequest(t, r, "POST", preview, body+delta+"}", 200, "")
			assert.Equal(t, "true", valid.Get("valid").Raw)
			assert.Equal(t, "[]", valid.Get("errors").Raw)
			assert.Equal(t, "4", valid.Get("projections.json_schema.properties.n.maximum").Raw)
			assert.Equal(t, "demo/a", valid.Get("projections.example.model").String())
			assert.False(t, valid.Get("projections.mcp_parameters.n.source").Exists())
			assert.Equal(t, "false", valid.Get("projections.mcp_parameters.n.required").Raw)
			assert.Equal(t, "override", valid.Get("effective.params.n.source").String())
			empty, err := model.GetModelContract(rows[0].Id)
			require.NoError(t, err)
			assert.Nil(t, empty)

			const put = `{"expected_revision":0,"template":"images.generate@1","delta":`
			for _, tc := range []struct {
				method, url, raw string
				status           int
				code             string
			}{
				{"GET", contractURL, "", 400, "MODEL_ID_REQUIRED"},
				{"GET", contractURL + "?model_name=gone", "", 404, "MODEL_NOT_FOUND"},
				{"POST", preview, "{", 400, "DELTA_INVALID_JSON"},
				{"POST", preview, body + `{"params":1}}`, 400, "DELTA_INVALID_JSON"},
				{"POST", preview, `{"model_id":` + id + `,"template":"x"}`, 404, "TEMPLATE_NOT_FOUND"},
				{"POST", preview, `{"model_id":9999,"template":"images.generate@1"}`, 404, "MODEL_NOT_FOUND"},
				{"PUT", path, "{", 400, "INVALID_REQUEST"},
				{"PUT", path, `{"template":"images.generate@1"}`, 400, "INVALID_REQUEST"},
				{"PUT", path, `{"expected_revision":0,"template":"x"}`, 404, "TEMPLATE_NOT_FOUND"},
				{"PUT", contractURL + "/9999", put + "{}}", 404, "MODEL_NOT_FOUND"},
				{"PUT", contractURL + "/" + strconv.Itoa(rows[2].Id), put + "{}}", 400, "MODEL_NOT_CONCRETE"},
				{"DELETE", contractURL + "/9999", "", 404, "MODEL_NOT_FOUND"},
				{"DELETE", path + "?expected_revision=-1", "", 400, "INVALID_REQUEST"},
				{"GET", gaps + "?limit=201", "", 400, "INVALID_REQUEST"},
				{"GET", gaps + "?limit=0", "", 400, "INVALID_REQUEST"},
				{"GET", gaps + "?offset=-1", "", 400, "INVALID_REQUEST"},
			} {
				contractRequest(t, r, tc.method, tc.url, tc.raw, tc.status, tc.code)
			}
			fail := contractRequest(t, r, "PUT", path, put+invalid+"}", 400, "MODEL_CONTRACT_INVALID")
			assert.Equal(t, "REQUIRED_NOT_LOOSENABLE", fail.Get("errors.0.code").String())
			channel := model.Channel{Name: "contracts", Type: 1, Models: "demo/a,alias", Group: "all", Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&channel).Error)
			require.NoError(t, channel.UpdateAbilities(db))
			created := contractRequest(t, r, "PUT", path, put+delta+"}", 200, "")
			assert.EqualValues(t, 1, created.Get("contract.revision").Int())
			assert.JSONEq(t, delta, created.Get("contract.delta").Raw)
			assert.JSONEq(t, valid.Get("effective").Raw, created.Get("effective").Raw)
			prices := contractRequest(t, r, "GET", "/api/pricing", "", 200, "")
			require.Len(t, prices.Array(), 2)
			for _, entry := range prices.Array() {
				name := entry.Get("model_name").String()
				projected := entry.Get("operation_contracts.0")
				assert.Equal(t, map[string]string{"demo/a": "contract", "alias": "alias"}[name], projected.Get("source").String())
				assert.Equal(t, name, projected.Get("example.model").String())
				assert.Equal(t, "4", projected.Get("params.n.max").Raw)
				assert.False(t, projected.Get("delta").Exists())
			}
			require.NoError(t, model.EnsureModelContractSchema())
			got := contractRequest(t, r, "GET", contractURL+"?model_id="+id, "", 200, "")
			assert.JSONEq(t, created.Raw, got.Raw)
			alias := contractRequest(t, r, "GET", contractURL+"?model_name=alias", "", 200, "")
			assert.Equal(t, "alias", alias.Get("template_source").String())
			assert.Equal(t, "demo/a", alias.Get("inherited_from").String())
			assert.Equal(t, "null", alias.Get("contract").Raw)
			assert.Equal(t, "alias", alias.Get("example.model").String())
			current := contractRequest(t, r, "GET", gaps+"?template=images.generate", "", 200, "")
			assert.Equal(t, "[]", current.Get("items").Raw)
			updated := contractRequest(t, r, "PUT", path, `{"expected_revision":1,"template":"images.generate@1","delta":null}`, 200, "")
			assert.Equal(t, "2", updated.Get("contract.revision").Raw)
			assert.Equal(t, "{}", updated.Get("contract.delta").Raw)
			for _, method := range []string{"PUT", "DELETE"} {
				conflict := contractRequest(t, r, method, path+"?expected_revision=1", put+"{}}", 409, "MODEL_CONTRACT_CONFLICT")
				assert.Equal(t, "2", conflict.Get("current_revision").Raw)
			}
			deleted := contractRequest(t, r, "DELETE", path+"?expected_revision=2", "", 200, "")
			assert.JSONEq(t, `{"deleted":true}`, deleted.Raw)
			contractRequest(t, r, "DELETE", path, "", 200, "")
			t.Run("UpsertBatch", func(t *testing.T) { testModelUpsertBatch(t, r, rows[0].Id) })
		})
	}
}

func testModelUpsertBatch(t *testing.T, r *gin.Engine, id int) {
	t.Helper()
	const upsert = "/api/models/upsert"
	const batch = "/api/models/batch"
	contractRequest(t, r, "POST", upsert, `{"model_name":"missing","patch":{"kind":"tool"}}`, 200, "MODEL_NOT_FOUND")
	for _, body := range []string{`{}`, `{"model_name":"x","create_if_missing":true,"patch":{"id":1}}`, `{"model_name":"x","create_if_missing":true,"patch":{"vendor_id":999}}`, `{"model_name":"demo/a","patch":{"license":"bad"}}`} {
		contractRequest(t, r, "POST", upsert, body, 200, "MODEL_UPSERT_INVALID")
	}
	contractRequest(t, r, "PATCH", "/api/models/"+strconv.Itoa(id), `{"price":1}`, 200, "MODEL_PATCH_INVALID")
	created := contractRequest(t, r, "POST", upsert, `{"model_name":"new","patch":{"status":1,"description":"keep","tags":["a","b"]},"create_if_missing":true}`, 200, "")
	assert.Equal(t, "created", created.Get("action").String())
	assert.Equal(t, "a,b", created.Get("model.tags").String())
	assert.True(t, created.Get("model.has_metadata").Bool())
	updated := contractRequest(t, r, "POST", upsert, `{"model_name":"new","patch":{"kind":"tool"}}`, 200, "")
	assert.Equal(t, "updated", updated.Get("action").String())
	assert.Equal(t, "keep", updated.Get("model.description").String())
	assert.Equal(t, "tool", updated.Get("model.kind").String())
	var tasksBefore, tasksAfter int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Count(&tasksBefore).Error)
	raw := fmt.Sprintf(`{"ids":[%d,%d],"model_names":["new","demo/a","new","gone"],"patch":{"license":"open"},"dry_run":true}`, id, id)
	dry := contractRequest(t, r, "POST", batch, raw, 200, "")
	assert.True(t, dry.Get("dry_run").Bool())
	assert.JSONEq(t, fmt.Sprintf("[%d,%d]", id, created.Get("model.id").Int()), dry.Get("updated").Raw)
	assert.JSONEq(t, `[{"model_name":"gone","error":"model not found"}]`, dry.Get("failed").Raw)
	invalid := contractRequest(t, r, "POST", batch, `{"model_names":["new"],"patch":{"alias_of":"new"},"dry_run":true}`, 200, "")
	assert.Equal(t, "new", invalid.Get("failed.0.model_name").String())
	assert.NotEmpty(t, invalid.Get("failed.0.error").String())
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Count(&tasksAfter).Error)
	assert.Equal(t, tasksBefore, tasksAfter)
	row, err := model.GetModelByName("new")
	require.NoError(t, err)
	assert.Empty(t, row.License)
	applied := contractRequest(t, r, "POST", batch, strings.Replace(raw, "true", "false", 1), 200, "")
	assert.Equal(t, "false", applied.Get("dry_run").Raw)
	assert.JSONEq(t, dry.Get("updated").Raw, applied.Get("updated").Raw)
	row, err = model.GetModelByName("new")
	require.NoError(t, err)
	assert.Equal(t, "open", row.License)

	// One ID and 200 distinct missing names exceed the limit after lookup.
	names := make([]string, modelBatchPatchLimit)
	for i := range names {
		names[i] = fmt.Sprintf("missing-%d", i)
	}
	var result struct {
		Success bool
		Message string
	}
	modelManagementRequest(t, BatchPatchModelMeta, "POST", batch, modelBatchPatchRequest{
		IDs: []int{id}, ModelNames: names, Patch: map[string]any{"license": "closed"},
	}, &result)
	assert.False(t, result.Success)
	assert.Contains(t, result.Message, "200")
	row, err = model.GetModelByName("demo/a")
	require.NoError(t, err)
	assert.Equal(t, "open", row.License)
}

func TestModelContractAccessToken(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	t.Cleanup(model.InvalidatePricingCache)
	require.NoError(t, db.AutoMigrate(&model.UserAccessToken{}, &model.SystemTask{}))
	require.NoError(t, model.EnsureModelContractSchema())
	user := model.User{Username: "contract-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "contract"}
	require.NoError(t, db.Create(&user).Error)
	read, _ := createScopedAccessToken(t, user.Id, 0, "model:read")
	write, _ := createScopedAccessToken(t, user.Id, 0, "model:write")
	r := contractTestRoutes(middleware.AdminAuth())
	m := model.Model{ModelName: "probe"}
	require.NoError(t, m.Insert())
	path := contractURL + "/" + strconv.Itoa(m.Id)
	body := `{"model_name":"probe","template":"images.generate@1","expected_revision":0}`
	for _, tc := range []struct {
		token, method, path string
		status              int
	}{
		{read, "POST", contractURL + "/preview", 200},
		{read, "PUT", path, 403},
		{read, "DELETE", path, 403},
		{read, "POST", "/api/models/upsert", 403},
		{write, "PUT", path, 200},
	} {
		resp := accessTokenRequest(r, tc.method, tc.path, tc.token, "", body)
		assert.Equal(t, tc.status, resp.Code, resp.Body.String())
		if tc.status == 403 {
			assert.Equal(t, "ACCESS_TOKEN_SCOPE_DENIED", gjson.Get(resp.Body.String(), "code").String())
		}
	}
}

// A contract pins its template version. When a newer version of the same
// operation is registered the model keeps working on the old version, reports
// outdated, and gaps suggests the upgrade carrying the stored delta.
func TestModelContractOutdatedTemplate(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	t.Cleanup(model.InvalidatePricingCache)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	require.NoError(t, model.EnsureModelContractSchema())
	r := contractTestRoutes()
	m := model.Model{ModelName: "upgrade-me", Status: 1, Endpoints: `{"image-generation":"/v1/images/generations"}`}
	require.NoError(t, m.Insert())
	id := strconv.Itoa(m.Id)
	path := contractURL + "/" + id
	const delta = `{"params":{"n":{"max":4}}}`
	created := contractRequest(t, r, "PUT", path, `{"expected_revision":0,"template":"images.generate@1","delta":`+delta+`}`, 200, "")
	assert.Equal(t, "images.generate@1", created.Get("template_id").String())
	assert.Equal(t, "false", created.Get("outdated").Raw)

	next, ok := modelregistry.GetTemplate("images.generate@1")
	require.True(t, ok)
	next.ID, next.Version, next.Title = "images.generate@2", 2, "Image generation v2"
	t.Cleanup(modelregistry.WithExtraTemplatesForTest(next))

	kept := contractRequest(t, r, "GET", contractURL+"?model_id="+id, "", 200, "")
	assert.Equal(t, "true", kept.Get("outdated").Raw)
	assert.Equal(t, "images.generate@1", kept.Get("template_id").String())
	assert.Equal(t, "4", kept.Get("effective.params.n.max").Raw)

	gaps := contractRequest(t, r, "GET", authoringURL+"/gaps", "", 200, "")
	assert.EqualValues(t, 1, gaps.Get("total").Int())
	assert.Equal(t, "images.generate@2", gaps.Get("items.0.template_id").String())
	assert.Equal(t, "outdated", gaps.Get("items.0.gaps.0.severity").String())
	assert.Equal(t, "1", gaps.Get("items.0.contract_revision").Raw)
	assert.Equal(t, "images.generate@2", gaps.Get("items.0.suggested_request.template").String())
	assert.JSONEq(t, delta, gaps.Get("items.0.suggested_request.delta").Raw)
	old := contractRequest(t, r, "GET", authoringURL+"/gaps?template=images.generate@1", "", 200, "")
	assert.EqualValues(t, 0, old.Get("total").Int())
	latest := contractRequest(t, r, "GET", authoringURL+"/gaps?template=images.generate@2", "", 200, "")
	assert.EqualValues(t, 1, latest.Get("total").Int())

	upgraded := contractRequest(t, r, "PUT", path, `{"expected_revision":1,"template":"images.generate@2","delta":`+delta+`}`, 200, "")
	assert.Equal(t, "images.generate@2", upgraded.Get("template_id").String())
	assert.Equal(t, "false", upgraded.Get("outdated").Raw)
	done := contractRequest(t, r, "GET", authoringURL+"/gaps", "", 200, "")
	assert.EqualValues(t, 0, done.Get("total").Int())
	assert.Equal(t, "[]", done.Get("items").Raw)
}
