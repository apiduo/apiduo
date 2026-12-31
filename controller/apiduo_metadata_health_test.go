package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMetadataHealthSearchBucketsStayUnfilteredAndReasonsPopulated(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, model.EnsureModelContractSchema())
	t.Cleanup(model.InvalidatePricingCache)

	suffix := common.GetUUID()[:8]
	rows := []model.Model{
		{ModelName: "mh-ready-explicit-" + suffix, Status: 1, NameRule: model.NameRuleExact, Kind: "model", OutputModalities: "image", Endpoints: `{"image-generation":"/v1/images/generations"}`},
		{ModelName: "mh-needs-facts-" + suffix, Status: 1, NameRule: model.NameRuleExact, Kind: "model", OutputModalities: "image"},
		{ModelName: "mh-misclassified-tool-" + suffix, Status: 1, NameRule: model.NameRuleExact, Kind: "tool", OutputModalities: "text"},
	}
	for i := range rows {
		require.NoError(t, db.Create(&rows[i]).Error)
	}
	// Save explicit contract for ready model
	_, err := model.SaveModelContract(rows[0].Id, 0, "images.generate@1", `{"params":{"size":{"enum":["1024x1024"]},"quality":{"enum":["low"]}}}`)
	require.NoError(t, err)

	full := model.MetadataHealthSearch("all", "", 200, 0)
	require.Equal(t, len(full.Buckets), 4)
	sum := 0
	for _, k := range []string{"ready", "needs_facts", "needs_review", "misclassified"} {
		sum += full.Buckets[k]
	}
	assert.Equal(t, sum, full.Total, "unfiltered bucket totals must equal Total")

	// Filter by needs_facts: buckets map must remain identical (cards do not collapse), Total = needs_facts count.
	nf := model.MetadataHealthSearch("needs_facts", "", 200, 0)
	assert.Equal(t, full.Buckets, nf.Buckets, "buckets summary must stay global regardless of filter")
	assert.Equal(t, full.Buckets["needs_facts"], nf.Total, "filtered Total must equal bucket count")

	foundReady := false
	for _, it := range model.MetadataHealthSearch("ready", suffix, 200, 0).Items {
		if it["model_name"] == rows[0].ModelName {
			foundReady = true
			reasons, ok := it["reasons"].([]string)
			require.True(t, ok)
			assert.Contains(t, reasons, "contract_ready")
			ops, _ := it["operations"].([]string)
			assert.Contains(t, ops, "images.generate")
		}
	}
	assert.True(t, foundReady, "ready model saved via explicit contract must be in ready bucket")

	// Search filter narrows items and Total without changing buckets.
	searched := model.MetadataHealthSearch("all", "mh-needs-facts-"+suffix, 10, 0)
	assert.Equal(t, full.Buckets, searched.Buckets)
	assert.Equal(t, 1, searched.Total)
	require.Len(t, searched.Items, 1)
	reasons, _ := searched.Items[0]["reasons"].([]string)
	assert.NotEmpty(t, reasons)

	// Pagination boundary
	paged := model.MetadataHealthSearch("all", suffix, 1, 0)
	assert.Equal(t, 3, paged.Total)
	assert.Len(t, paged.Items, 1)
	assert.Equal(t, 1, paged.Limit)

	// HTTP endpoint smoke via GetModelAuthoringGaps with view=metadata-health
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/apiduo/model-authoring/gaps?view=metadata-health&bucket=ready&search="+rows[0].ModelName+"&limit=10&offset=0", nil)
	GetModelAuthoringGaps(c)
	require.Equal(t, http.StatusOK, w.Code)
	var body struct {
		Success bool                       `json:"success"`
		Data    model.MetadataHealthReport `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.True(t, body.Success)
	assert.Equal(t, full.Buckets, body.Data.Buckets)
	assert.Equal(t, 1, body.Data.Total)
	require.Len(t, body.Data.Items, 1)
}
