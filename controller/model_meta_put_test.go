package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateModelMetaPreservesOmittedCatalogFields(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	row := &model.Model{
		ModelName:    "put-preserve",
		Description:  "old",
		Status:       1,
		SyncOfficial: 1,
		SortOrder:    5,
		SunsetDate:   "2026-12-31",
	}
	require.NoError(t, row.Insert())
	body := map[string]any{
		"id":            row.Id,
		"model_name":    row.ModelName,
		"description":   "new",
		"status":        1,
		"sync_official": 1,
	}
	response := modelManagementRequest(t, UpdateModelMeta, http.MethodPut, "/api/models/", body, nil)
	assert.Contains(t, response.Body.String(), `"success":true`, response.Body.String())
	var saved model.Model
	require.NoError(t, db.First(&saved, row.Id).Error)
	assert.Equal(t, "new", saved.Description)
	assert.Equal(t, 5, saved.SortOrder, "omitted sort_order must keep the locked row's value")
	assert.Equal(t, "2026-12-31", saved.SunsetDate, "omitted sunset_date must keep the locked row's value")

	body["sort_order"] = 0
	body["sunset_date"] = ""
	response = modelManagementRequest(t, UpdateModelMeta, http.MethodPut, "/api/models/", body, nil)
	assert.Contains(t, response.Body.String(), `"success":true`, response.Body.String())
	require.NoError(t, db.First(&saved, row.Id).Error)
	assert.Zero(t, saved.SortOrder, "explicit zero must still clear the custom order")
	assert.Empty(t, saved.SunsetDate, "explicit empty sunset_date must still clear the date")
}
