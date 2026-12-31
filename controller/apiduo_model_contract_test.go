package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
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

var contractTestDatabases = []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}}

// The 0.0.354 table predates deleted_at.
type modelContractV354 struct {
	Id        int    `gorm:"primaryKey"`
	ModelId   int    `gorm:"not null;uniqueIndex:uk_apiduo_model_contract_model"`
	ModelName string `gorm:"size:191;not null;default:''"`
	Template  string `gorm:"size:64;not null;default:''"`
	Delta     string `gorm:"type:text"`
	Revision  int64  `gorm:"not null;default:1"`
	CreatedAt int64  `gorm:"bigint"`
	UpdatedAt int64  `gorm:"bigint"`
}

func (modelContractV354) TableName() string { return "apiduo_model_contracts" }

func TestModelContractSchemaUpgrade(t *testing.T) {
	for _, dialect := range contractTestDatabases {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env)
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			t.Cleanup(model.InvalidatePricingCache)
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &modelContractV354{}))
			require.False(t, db.Migrator().HasColumn(&model.ModelContract{}, "deleted_at"))
			m := model.Model{ModelName: "legacy", Status: 1}
			require.NoError(t, m.Insert())
			old := modelContractV354{ModelId: m.Id, ModelName: m.ModelName, Template: "images.generate@1", Delta: `{"params":{"n":{"max":4}}}`, Revision: 7, CreatedAt: 123, UpdatedAt: 456}
			require.NoError(t, db.Create(&old).Error)
			for range 2 {
				require.NoError(t, model.EnsureModelContractSchema())
				require.True(t, db.Migrator().HasIndex(&model.ModelContract{}, "uk_apiduo_model_contract_model"))
				row, err := model.GetModelContract(m.Id)
				require.NoError(t, err)
				require.Equal(t, &model.ModelContract{Id: old.Id, ModelId: m.Id, ModelName: m.ModelName, Template: old.Template, Delta: old.Delta, Revision: 7, CreatedAt: 123, UpdatedAt: 456}, row)
			}
			require.Error(t, db.Create(&model.ModelContract{ModelId: m.Id}).Error)
			require.NoError(t, model.DeleteModelContract(m.Id, 7))
			require.NoError(t, model.EnsureModelContractSchema())
			revived, err := model.SaveModelContract(m.Id, 0, old.Template, "{}")
			require.NoError(t, err)
			assert.Equal(t, old.Id, revived.Id)
			assert.EqualValues(t, 8, revived.Revision)
		})
	}
}

func TestModelContractAuthoringAPI(t *testing.T) {
	for _, dialect := range contractTestDatabases {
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
				{ModelName: "sora", Status: 1, Endpoints: `{"openai-video":"/v1/videos"}`},
				{ModelName: "mixed", Status: 1, Endpoints: `{"openai-video":"/v1/videos","deepseek-tools-search":"/v1/tools/search"}`},
			}
			for i := range rows {
				require.NoError(t, rows[i].Insert())
			}
			require.NoError(t, db.Delete(&rows[6]).Error)
			id := strconv.Itoa(rows[0].Id)
			path := contractURL + "/" + id
			templates := contractRequest(t, r, "GET", contractURL+"/templates", "", 200, "")
			assert.Len(t, templates.Get("templates").Array(), 11)
			assert.NotEmpty(t, templates.Get("templates.0.params.prompt.example").String())
			guide := contractRequest(t, r, "GET", authoringURL+"/guide", "", 200, "")
			assert.Len(t, guide.Get("workflow").Array(), 7)
			assert.Equal(t, "Inspect operations and needs_delta before editing", guide.Get("workflow.2.action").String())
			assert.Contains(t, guide.Get("rules").Raw, "checks only for missing or outdated contracts")
			assert.Contains(t, guide.Get("rules").Raw, "Contract endpoints use HTTP 400")
			assert.Contains(t, guide.Get("rules").Raw, "404 for unknown models or templates")
			assert.Contains(t, guide.Get("rules").Raw, "409 for MODEL_CONTRACT_CONFLICT")
			assert.Contains(t, guide.Get("rules").Raw, "Metadata PATCH, batch and upsert return HTTP 200 with success:false")
			assert.Contains(t, guide.Get("rules").Raw, "model is reserved and read-only on every template")
			assert.Equal(t, "POST /api/models/upsert", guide.Get("endpoints.upsert_metadata").String())
			assert.Equal(t, "docs/apiduo/model-contracts.md", guide.Get("docs").String())
			schema := contractRequest(t, r, "GET", "/api/models/schema", "", 200, "")
			assert.JSONEq(t, guide.Get("workflow").Raw, schema.Get("workflow").Raw)
			assert.Equal(t, "POST "+contractURL+"/preview", schema.Get("contract.preview").String())
			assert.Contains(t, schema.Get("endpoints.batch").String(), "model_names")
			assert.Contains(t, schema.Get("endpoints.batch").String(), "dry_run")
			assert.Contains(t, schema.Get("endpoints.upsert").String(), "create_if_missing")
			assert.Equal(t, "same as PATCH /api/models/:id", schema.Get("limits.upsert_patch").String())
			v := contractRequest(t, r, "GET", contractURL+"?model_name=%20demo%2Fa%20", "", 200, "")
			assert.Equal(t, "null", v.Get("contract").Raw)
			assert.Equal(t, "template", v.Get("template_source").String())
			assert.Equal(t, "images.generate@1", v.Get("template_id").String())
			assert.Equal(t, "false", v.Get("outdated").Raw)
			assert.Equal(t, "false", v.Get("effective.params.n.required").Raw)
			assert.Equal(t, "A serene koi pond at sunset.", v.Get("effective.params.prompt.example").String())
			assert.Equal(t, "demo/a", v.Get("example.model").String())
			none := contractRequest(t, r, "GET", contractURL+"?model_name=other", "", 200, "")
			assert.Equal(t, "null", none.Get("contract").Raw)
			assert.Equal(t, "[]", none.Get("endpoint_types").Raw)
			assert.False(t, none.Get("effective").Exists())

			gaps := authoringURL + "/gaps"
			missing := contractRequest(t, r, "GET", gaps+"?limit=1&offset=1", "", 200, "")
			assert.EqualValues(t, 3, missing.Get("total").Int())
			assert.EqualValues(t, 1, missing.Get("offset").Int())
			assert.Equal(t, "demo-b", missing.Get("items.0.model_name").String())
			video := contractRequest(t, r, "GET", gaps+"?template=video.ark.create", "", 200, "")
			assert.EqualValues(t, 1, video.Get("total").Int())
			assert.Equal(t, "demo-b", video.Get("items.0.model_name").String())
			search := contractRequest(t, r, "GET", gaps+"?template=tools.search", "", 200, "")
			assert.Equal(t, "mixed", search.Get("items.0.model_name").String())
			assert.JSONEq(t, `["deepseek-tools-search","openai-video"]`, search.Get("items.0.endpoint_types").Raw)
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
			const body = `{"model_name":" demo/a ","template":"images.generate@1","delta":`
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
				{"POST", preview, `{"model_name":"demo/a","template":"images.generate@1","params":{"n":{"max":4}}}`, 400, "DELTA_INVALID_JSON"},
				{"POST", preview, body + delta + "}{}", 400, "DELTA_INVALID_JSON"},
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
			assert.False(t, created.Get("contract.deleted_at").Exists())
			assert.JSONEq(t, delta, created.Get("contract.delta").Raw)
			assert.JSONEq(t, valid.Get("effective").Raw, created.Get("effective").Raw)
			for _, suffix := range []string{`,"params":{"n":{"max":2}}}`, `,"model_id":` + id + `}`, `,"model_name":"demo/a"}`, `}{}`} {
				contractRequest(t, r, "PUT", path, `{"expected_revision":1,"template":"images.generate@1"`+suffix, 400, "INVALID_REQUEST")
			}
			prices := contractRequest(t, r, "GET", "/api/pricing", "", 200, "")
			require.Len(t, prices.Array(), 2)
			for _, entry := range prices.Array() {
				name := entry.Get("model_name").String()
				projected := entry.Get("operation_contracts.0")
				assert.Equal(t, map[string]string{"demo/a": "contract", "alias": "alias"}[name], projected.Get("source").String())
				assert.Equal(t, name, projected.Get("example.model").String())
				assert.Equal(t, "4", projected.Get("params.n.max").Raw)
				assert.Equal(t, "/v1/images/generations", projected.Get("path").String())
				assert.Equal(t, "/async/v1/images/generations/{id}", projected.Get("async_operation.poll.path").String())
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
			t.Run("Recreate", func(t *testing.T) { testModelContractRecreate(t, r, id) })
			t.Run("Limits", func(t *testing.T) { testModelContractLimits(t, r, rows[5].Id) })
			t.Run("UpsertBatch", func(t *testing.T) { testModelUpsertBatch(t, r, rows[0].Id) })
		})
	}
}

func testModelContractRecreate(t *testing.T, r *gin.Engine, id string) {
	t.Helper()
	path := contractURL + "/" + id
	read := contractURL + "?model_id=" + id
	first := contractRequest(t, r, "GET", read, "", 200, "")
	require.Equal(t, "1", first.Get("contract.revision").Raw)
	deleted := contractRequest(t, r, "DELETE", path+"?expected_revision=1", "", 200, "")
	assert.JSONEq(t, `{"deleted":true}`, deleted.Raw)
	empty := contractRequest(t, r, "GET", read, "", 200, "")
	assert.Equal(t, "null", empty.Get("contract").Raw)
	assert.Equal(t, "template", empty.Get("template_source").String())
	const stale = `{"expected_revision":1,"template":"images.generate@1","delta":{}}`
	conflict := contractRequest(t, r, "PUT", path, stale, 409, "MODEL_CONTRACT_CONFLICT")
	assert.Equal(t, "0", conflict.Get("current_revision").Raw)
	const delta = `{"params":{"voice":{"enum":["nova"]}}}`
	second := contractRequest(t, r, "PUT", path, `{"expected_revision":0,"template":"audio.speech@1","delta":`+delta+`}`, 200, "")
	require.Equal(t, "2", second.Get("contract.revision").Raw)
	assert.Equal(t, "audio.speech@1", second.Get("contract.template").String())
	assert.JSONEq(t, delta, second.Get("contract.delta").Raw)
	for _, tc := range []struct{ method, url, body string }{
		{"PUT", path, stale},
		{"DELETE", path + "?expected_revision=1", ""},
		{"PUT", path, `{"expected_revision":0,"template":"images.generate@1"}`},
	} {
		conflict := contractRequest(t, r, tc.method, tc.url, tc.body, 409, "MODEL_CONTRACT_CONFLICT")
		assert.Equal(t, "2", conflict.Get("current_revision").Raw)
		unchanged := contractRequest(t, r, "GET", read, "", 200, "")
		assert.JSONEq(t, second.Get("contract").Raw, unchanged.Get("contract").Raw)
	}
	for _, suffix := range []string{"?expected_revision=2", "?expected_revision=2", ""} {
		contractRequest(t, r, "DELETE", path+suffix, "", 200, "")
	}
	third := contractRequest(t, r, "PUT", path, `{"expected_revision":0,"template":"images.generate@1"}`, 200, "")
	assert.Equal(t, "3", third.Get("contract.revision").Raw)
	assert.Equal(t, "{}", third.Get("contract.delta").Raw)
	for i, emptyDelta := range []string{"null", "{}"} {
		body := fmt.Sprintf(`{"expected_revision":%d,"template":"images.generate@1","delta":%s}`, 3+i, emptyDelta)
		updated := contractRequest(t, r, "PUT", path, body, 200, "")
		assert.EqualValues(t, 4+i, updated.Get("contract.revision").Int())
		assert.Equal(t, "{}", updated.Get("contract.delta").Raw)
	}
	contractRequest(t, r, "DELETE", path, "", 200, "")
}

func testModelContractLimits(t *testing.T, r *gin.Engine, id int) {
	t.Helper()
	path := contractURL + "/" + strconv.Itoa(id)
	const put = `{"expected_revision":1,"template":"images.generate@1","delta":`
	preview := fmt.Sprintf(`{"model_id":%d,"template":"images.generate@1","delta":`, id)
	large := strings.Repeat("a", 31*1024)
	created := contractRequest(t, r, "PUT", path, `{"expected_revision":0,"template":"images.generate@1","delta":{`+
		strings.Repeat(" ", 2048)+`"params":{"size":{"default":"`+large+`"}}}}`, 200, "")
	require.Equal(t, large, created.Get("contract.delta.params.size.default").String())
	params := make(map[string]modelregistry.ParamSpec)
	for i := range 65 {
		params["extra"+strconv.Itoa(i)] = modelregistry.ParamSpec{Type: "string"}
	}
	values := make([]any, 257)
	for i := range values {
		values[i] = strconv.Itoa(i)
	}
	for _, tc := range []struct {
		code   string
		params map[string]modelregistry.ParamSpec
	}{
		{"DELTA_TOO_LARGE", map[string]modelregistry.ParamSpec{"size": {Default: strings.Repeat("x", 40*1024)}}},
		{"PARAM_LIMIT_EXCEEDED", params},
		{"ENUM_TOO_LARGE", map[string]modelregistry.ParamSpec{"size": {Enum: values}}},
	} {
		raw, err := common.Marshal(modelregistry.Delta{Params: tc.params})
		require.NoError(t, err)
		bad := contractRequest(t, r, "POST", contractURL+"/preview", preview+string(raw)+"}", 200, "")
		assert.Equal(t, "false", bad.Get("valid").Raw)
		assert.Equal(t, tc.code, bad.Get("errors.0.code").String())
		assert.NotEmpty(t, bad.Get("errors.0.hint").String())
		rejected := contractRequest(t, r, "PUT", path, put+string(raw)+"}", 400, "MODEL_CONTRACT_INVALID")
		assert.JSONEq(t, bad.Get("errors").Raw, rejected.Get("errors").Raw)
	}
	stored := contractRequest(t, r, "GET", contractURL+"?model_id="+strconv.Itoa(id), "", 200, "")
	assert.JSONEq(t, created.Get("contract").Raw, stored.Get("contract").Raw)
}

func testModelUpsertBatch(t *testing.T, r *gin.Engine, id int) {
	t.Helper()
	const upsert = "/api/models/upsert"
	const batch = "/api/models/batch"
	for _, body := range []string{
		`{"model_name":"x","patch":{"kind":"tool"},"dry_run":true}`,
		`{"model_name":"x","patch":{"kind":"tool"},"create_if_missing":true,"dry_run":true}`,
		`{"model_name":"x","patch":{"kind":"tool"},"create_if_missing":null}`,
		`{"model_name":"x","patch":{"kind":"tool"},"create_if_missing":"true"}`,
		`{"model_name":"x","patch":{"kind":"tool"},"create_if_missing":true}{}`,
	} {
		contractRequest(t, r, "POST", upsert, body, 200, "MODEL_UPSERT_INVALID")
		_, err := model.GetModelByName("x")
		require.ErrorIs(t, err, model.ErrModelContractModelNotFound)
	}
	contractRequest(t, r, "POST", upsert, `{"model_name":"missing","patch":{"kind":"tool"}}`, 200, "MODEL_NOT_FOUND")
	maxName := strings.Repeat("字", 128)
	tooLong := contractRequest(t, r, "POST", upsert, `{"model_name":" `+maxName+`字 ","create_if_missing":true,"patch":{"kind":"tool"}}`, 200, "MODEL_UPSERT_INVALID")
	assert.Contains(t, tooLong.Get("message").String(), "128")
	_, err := model.GetModelByName(maxName + "字")
	require.ErrorIs(t, err, model.ErrModelContractModelNotFound)
	boundary := contractRequest(t, r, "POST", upsert, `{"model_name":" `+maxName+` ","create_if_missing":true,"patch":{"kind":"tool"}}`, 200, "")
	assert.Equal(t, "created", boundary.Get("action").String())
	assert.Equal(t, maxName, boundary.Get("model.model_name").String())
	for _, body := range []string{`{}`, `{"model_name":"x","create_if_missing":true,"patch":{"id":1}}`, `{"model_name":"x","create_if_missing":true,"patch":{"vendor_id":999}}`, `{"model_name":"demo/a","patch":{"license":"bad"}}`} {
		contractRequest(t, r, "POST", upsert, body, 200, "MODEL_UPSERT_INVALID")
	}
	contractRequest(t, r, "PATCH", "/api/models/"+strconv.Itoa(id), `{"price":1}`, 200, "MODEL_PATCH_INVALID")
	created := contractRequest(t, r, "POST", upsert, `{"model_name":"new","patch":{"status":1,"description":"keep","tags":["a","b"]},"create_if_missing":true}`, 200, "")
	assert.Equal(t, "created", created.Get("action").String())
	assert.Equal(t, "a,b", created.Get("model.tags").String())
	assert.True(t, created.Get("model.has_metadata").Bool())
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		contractRequest(t, r, "POST", upsert, `{"model_name":"NEW","patch":{"description":"changed"}}`, 200, "MODEL_NOT_FOUND")
		duplicate := contractRequest(t, r, "POST", upsert, `{"model_name":"NEW","create_if_missing":true,"patch":{"description":"changed"}}`, 200, "MODEL_UPSERT_INVALID")
		assert.Equal(t, "Model name already exists", duplicate.Get("message").String())
	}
	updated := contractRequest(t, r, "POST", upsert, `{"model_name":"new","patch":{"kind":"tool"}}`, 200, "")
	assert.Equal(t, "updated", updated.Get("action").String())
	assert.Equal(t, "keep", updated.Get("model.description").String())
	assert.Equal(t, "tool", updated.Get("model.kind").String())
	var tasksBefore, tasksAfter int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Count(&tasksBefore).Error)
	for _, control := range []string{`"dryRun":true}`, `"dry_run":null}`, `"dry_run":"true"}`, `"dry_run":1}`, `"dry_run":false}{}`} {
		body := `{"model_names":["new"],"patch":{"license":"open"},` + control
		req := httptest.NewRequest("POST", batch, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "false", gjson.Get(w.Body.String(), "success").Raw, body)
		row, err := model.GetModelByName("new")
		require.NoError(t, err)
		require.Empty(t, row.License)
	}
	raw := fmt.Sprintf(`{"ids":[%d,%d],"model_names":["new","demo/a","new","gone"],"patch":{"license":"open"},"dry_run":true}`, id, id)
	dry := contractRequest(t, r, "POST", batch, raw, 200, "")
	assert.True(t, dry.Get("dry_run").Bool())
	assert.JSONEq(t, fmt.Sprintf("[%d,%d]", id, created.Get("model.id").Int()), dry.Get("updated").Raw)
	assert.JSONEq(t, `[{"id":0,"model_name":"gone","error":"model not found"}]`, dry.Get("failed").Raw)
	invalidIDs := contractRequest(t, r, "POST", batch, `{"ids":[0,-3],"model_names":[""],"patch":{"kind":"tool"}}`, 200, "")
	assert.JSONEq(t, `[{"id":0,"model_name":"","error":"model not found"},{"id":0,"model_name":"","error":"invalid model id"},{"id":-3,"model_name":"","error":"invalid model id"}]`, invalidIDs.Get("failed").Raw)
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

	for _, dryRun := range []bool{true, false} {
		t.Run(fmt.Sprintf("rename_dry_run_%t", dryRun), func(t *testing.T) {
			name := fmt.Sprintf("before-%t", dryRun)
			m := model.Model{ModelName: name, Description: "keep"}
			require.NoError(t, m.Insert())
			// Rename after the batch lookup has materialized its results, before the per-ID lock.
			const callback = "test:rename_batch_target"
			queries := model.DB.Callback().Query()
			require.NoError(t, queries.After("gorm:query").Register(callback, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*[]model.Model); !ok || m.ModelName != name {
					return
				}
				m.ModelName = name + "-renamed"
				require.NoError(t, m.Update())
			}))
			t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })
			body := fmt.Sprintf(`{"ids":[%d],"model_names":[%q],"dry_run":%t,"patch":{"description":"changed"}}`, m.Id, name, dryRun)
			response := contractRequest(t, r, "POST", batch, body, 200, "")
			assert.JSONEq(t, "[]", response.Get("updated").Raw)
			assert.JSONEq(t, fmt.Sprintf(`[{"id":%d,"model_name":%q,"error":"model name changed; look up the model again"}]`, m.Id, name), response.Get("failed").Raw)
			saved, err := model.GetModelByName(name + "-renamed")
			require.NoError(t, err)
			assert.Equal(t, "keep", saved.Description)
		})
	}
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
		body := `{"template":"images.generate@1","expected_revision":0}`
		if tc.path == contractURL+"/preview" {
			body = `{"model_name":"probe","template":"images.generate@1"}`
		}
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

func TestModelContractOperations(t *testing.T) {
	for _, dialect := range contractTestDatabases {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env)
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			require.NoError(t, model.EnsureModelContractSchema())
			r := contractTestRoutes()
			m := model.Model{ModelName: "multi", Status: 1, Endpoints: `{"openai":"/v1/chat/completions","image-generation":"/v1/images/generations"}`}
			require.NoError(t, m.Insert())
			for _, row := range []model.Model{
				{ModelName: "no-evidence", Status: 1},
				{ModelName: "alias", AliasOf: "multi", Status: 1},
				{ModelName: "rule", NameRule: model.NameRulePrefix, Status: 1},
				{ModelName: "hidden", Status: 0},
			} {
				require.NoError(t, row.Insert())
			}
			channel := model.Channel{Name: "contracts", Type: constant.ChannelTypeOpenAI, Models: m.ModelName, Group: "all", Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&channel).Error)
			require.NoError(t, channel.UpdateAbilities(db))
			model.RefreshPricing()
			id := strconv.Itoa(m.Id)
			path := contractURL + "/" + id
			read := contractURL + "?model_id=" + id
			gaps := authoringURL + "/gaps?view=operations"
			page := contractRequest(t, r, "GET", gaps+"&limit=1", "", 200, "")
			assert.EqualValues(t, 2, page.Get("total").Int())
			require.Len(t, page.Get("items").Array(), 1)
			item := page.Get("items.0")
			assert.Equal(t, "multi", item.Get("model_name").String())
			require.Len(t, item.Get("operations").Array(), 2)
			assert.Equal(t, "chat.completions", item.Get("operations.1.operation").String())
			assert.Equal(t, "derived", item.Get("operations.1.state").String())
			assert.Equal(t, "false", item.Get("operations.1.needs_delta").Raw)
			assert.Equal(t, "info", item.Get(`gaps.#(field=="capabilities").severity`).String())
			assert.Equal(t, "info", item.Get(`gaps.#(field=="max_output_tokens").severity`).String())
			unknown := contractRequest(t, r, "GET", gaps+"&offset=1", "", 200, "")
			assert.Equal(t, "no-evidence", unknown.Get("items.0.model_name").String())
			assert.Equal(t, "[]", unknown.Get("items.0.operations").Raw)
			assert.Contains(t, unknown.Get("items.0.gaps.0.hint").String(), "OPERATION_UNCONFIRMED")
			for _, filter := range []string{"chat.completions", "chat.completions@1"} {
				filtered := contractRequest(t, r, "GET", gaps+"&template="+filter, "", 200, "")
				assert.EqualValues(t, 1, filtered.Get("total").Int())
				assert.Equal(t, "chat.completions", filtered.Get("items.0.operations.0.operation").String())
			}
			saved := contractRequest(t, r, "PUT", path, `{"expected_revision":0,"template":"images.generate@1","delta":{"params":{"n":{"max":4}}}}`, 200, "")
			assert.Equal(t, "images.generate", saved.Get("selected_operation").String())
			require.Len(t, saved.Get("operations").Array(), 2)
			assert.Equal(t, "4", saved.Get("operations.0.params.n.max").Raw)
			assert.Equal(t, "explicit", saved.Get("operations.0.evidence").String())
			assert.Equal(t, "declared", saved.Get("operations.1.evidence").String())
			assert.Equal(t, "chat.completions", saved.Get("operations.1.operation").String())
			prices := contractRequest(t, r, "GET", "/api/pricing", "", 200, "")
			assert.JSONEq(t, saved.Get("operations").Raw, prices.Get("0.operation_contracts").Raw)
			chat := contractRequest(t, r, "GET", read+"&operation=chat.completions", "", 200, "")
			assert.Equal(t, "images.generate", chat.Get("override_operation").String())
			assert.Equal(t, "false", chat.Get("can_save_independently").Raw)
			assert.Equal(t, "chat.completions", chat.Get("selected_operation").String())
			assert.Equal(t, "template", chat.Get("template_source").String())
			assert.JSONEq(t, saved.Get("contract").Raw, chat.Get("contract").Raw)
			assert.False(t, chat.Get("effective.params.n").Exists())
			assert.True(t, chat.Get("effective.params.stream").Exists())
			assert.Contains(t, chat.Get("effective.conditional").Value(), "stream")
			assert.Equal(t, "CAPABILITY_UNKNOWN", chat.Get("diagnostics.0.code").String())
			const draft = `"template":"chat.completions@1","delta":{"params":{"max_tokens":{"default":4096,"max":8192}}}}`
			preview := `{"model_name":"multi",` + draft
			valid := contractRequest(t, r, "POST", contractURL+"/preview", preview, 200, "")
			require.True(t, valid.Get("valid").Bool())
			assert.Equal(t, "POST", valid.Get("projections.request_example.method").String())
			assert.Equal(t, "/v1/chat/completions", valid.Get("projections.request_example.path").String())
			assert.JSONEq(t, valid.Get("projections.example").Raw, valid.Get("projections.request_example.body").Raw)
			patch := "/api/models/" + id
			contractRequest(t, r, "PATCH", patch, `{"max_output_tokens":2048,"capabilities":["streaming","function_calling","reasoning"]}`, 200, "")
			put := `{"expected_revision":1,` + draft
			rejected := contractRequest(t, r, "PUT", path, put, 400, "MODEL_CONTRACT_INVALID")
			assert.Equal(t, "MODEL_LIMIT_CONFLICT", rejected.Get("errors.0.code").String())
			invalid := contractRequest(t, r, "POST", contractURL+"/preview", preview, 200, "")
			assert.Equal(t, "false", invalid.Get("valid").Raw)
			assert.JSONEq(t, rejected.Get("errors").Raw, invalid.Get("errors").Raw)
			contractRequest(t, r, "PATCH", patch, `{"max_output_tokens":4096}`, 200, "")
			stored := contractRequest(t, r, "PUT", path, put, 200, "")
			assert.Equal(t, "chat.completions", stored.Get("selected_operation").String())
			assert.Equal(t, "true", stored.Get("can_save_independently").Raw)
			assert.Equal(t, "4096", stored.Get("effective.params.max_tokens.max").Raw)
			for _, name := range []string{"tools", "stream", "reasoning_effort"} {
				assert.True(t, stored.Get("effective.params."+name).Exists())
			}
			contractRequest(t, r, "PATCH", patch, `{"max_output_tokens":512}`, 200, "")
			conflict := contractRequest(t, r, "GET", contractURL+"?model_name=multi&operation=chat.completions", "", 200, "")
			assert.JSONEq(t, stored.Get("contract").Raw, conflict.Get("contract").Raw)
			assert.Equal(t, "blocker", conflict.Get(`diagnostics.#(code=="MODEL_LIMIT_CONFLICT").severity`).String())
			assert.False(t, conflict.Get("example").Exists())
			require.Len(t, conflict.Get("operations").Array(), 1)
			assert.Equal(t, "images.generate", conflict.Get("operations.0.operation").String())
			prices = contractRequest(t, r, "GET", "/api/pricing", "", 200, "")
			assert.JSONEq(t, conflict.Get("operations").Raw, prices.Get("0.operation_contracts").Raw)
			page = contractRequest(t, r, "GET", gaps+"&template=chat.completions", "", 200, "")
			assert.Equal(t, "conflict", page.Get("items.0.operations.0.state").String())
			assert.Equal(t, "blocker", page.Get("items.0.gaps.0.severity").String())
			assert.Equal(t, "true", page.Get("items.0.operations.0.needs_delta").Raw)
		})
	}
}

func TestModelContractRelayExamples(t *testing.T) {
	for _, tc := range []struct {
		id     string
		format types.RelayFormat
		want   dto.Request
	}{
		{"chat.completions", types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{}},
		{"messages.create", types.RelayFormatClaude, &dto.ClaudeRequest{}},
		{"responses.create", types.RelayFormatOpenAIResponses, &dto.OpenAIResponsesRequest{}},
		{"gemini.generate", types.RelayFormatGemini, &dto.GeminiChatRequest{}},
		{"embeddings.create", types.RelayFormatEmbedding, &dto.EmbeddingRequest{}},
		{"rerank", types.RelayFormatRerank, &dto.RerankRequest{}},
		{"tools.fetch", types.RelayFormatDeepSeekTools, &dto.DeepSeekToolsRequest{}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			tpl, ok := modelregistry.GetTemplate(tc.id + "@1")
			require.True(t, ok)
			eff, issues, _ := modelregistry.ResolveForModel(tpl, modelregistry.Delta{}, modelregistry.ModelFacts{Capabilities: []string{"streaming"}})
			require.Empty(t, issues)
			for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens", "generationConfig"} {
				p, ok := tpl.Params[key]
				if !ok {
					continue
				}
				if key == "generationConfig" {
					p = p.Properties["maxOutputTokens"]
				}
				require.NotNil(t, p.Max)
				n := uint(*p.Max)
				assert.False(t, helper.ExceedsMaxTokensLimit(&n))
				assert.True(t, helper.ExceedsMaxTokensLimit(new(n+1)))
			}
			for _, stream := range []bool{false, true} {
				if stream && !modelregistry.IsConversation(tc.id) {
					continue
				}
				example, issues := modelregistry.RequestExampleFor(*eff, "demo", stream)
				require.Empty(t, issues)
				raw, err := common.Marshal(example.Body)
				require.NoError(t, err)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(example.Method, example.Path, bytes.NewReader(raw))
				c.Request.Header.Set("Content-Type", "application/json")
				parsed, err := helper.GetAndValidateRequest(c, tc.format)
				require.NoError(t, err)
				require.IsType(t, tc.want, parsed)
				assert.Equal(t, stream, parsed.IsStream(c.Request))
				switch req := parsed.(type) {
				case *dto.GeneralOpenAIRequest:
					assert.Equal(t, "demo", req.Model)
					assert.Len(t, req.Messages, 1)
				case *dto.ClaudeRequest:
					assert.Equal(t, "demo", req.Model)
					assert.Len(t, req.Messages, 1)
					require.NotNil(t, req.MaxTokens)
					assert.EqualValues(t, 1024, *req.MaxTokens)
				case *dto.OpenAIResponsesRequest:
					assert.Equal(t, "demo", req.Model)
					assert.JSONEq(t, `"Say hello."`, string(req.Input))
				case *dto.GeminiChatRequest:
					assert.Len(t, req.Contents, 1)
				case *dto.EmbeddingRequest:
					assert.Equal(t, "demo", req.Model)
					assert.Equal(t, "A small koi pond.", req.Input)
				case *dto.RerankRequest:
					assert.Equal(t, "demo", req.Model)
					assert.Len(t, req.Documents, 1)
				case *dto.DeepSeekToolsRequest:
					assert.JSONEq(t, `{"url":"https://example.com/"}`, string(req.RawBody))
				}
			}
		})
	}
}

func TestModelContractGeminiDistribution(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	t.Cleanup(model.InvalidatePricingCache)
	require.NoError(t, model.EnsureModelContractSchema())
	const name = "demo 字%2F"
	m := model.Model{ModelName: name, Status: 1, Capabilities: "streaming", Endpoints: `["gemini"]`}
	require.NoError(t, m.Insert())
	channel := model.Channel{Name: "gemini", Type: constant.ChannelTypeGemini, Models: name, Group: "default", Status: common.ChannelStatusEnabled, Key: "sk-change-me"}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.UpdateAbilities(db))
	model.RefreshPricing()
	preview := contractRequest(t, contractTestRoutes(), "POST", contractURL+"/preview", fmt.Sprintf(`{"model_id":%d,"template":"gemini.generate@1"}`, m.Id), 200, "")
	require.True(t, preview.Get("valid").Bool())
	example := preview.Get("projections.request_example")
	assert.Equal(t, "/v1beta/models/demo%20%E5%AD%97%252F:generateContent", example.Get("path").String())
	assert.False(t, example.Get("body.model").Exists())
	r := gin.New()
	r.POST("/v1beta/models/*action", func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	}, middleware.Distribute(), func(c *gin.Context) { c.String(http.StatusOK, c.GetString("original_model")) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", example.Get("path").String(), strings.NewReader(example.Get("body").Raw)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, name, w.Body.String())
}
