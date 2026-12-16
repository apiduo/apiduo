package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateModelMetaStatusOnlyRequiresExistingModel(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.SystemTask{}))
	existing := &model.Model{ModelName: "status-guard-existing", Status: 1}
	require.NoError(t, existing.Insert())

	missing := modelManagementRequest(t, UpdateModelMeta, http.MethodPut, "/api/models/?status_only=true",
		map[string]any{"id": 999999, "status": 0}, nil)
	assert.Contains(t, missing.Body.String(), `"success":false`)

	sameValue := modelManagementRequest(t, UpdateModelMeta, http.MethodPut, "/api/models/?status_only=true",
		map[string]any{"id": existing.Id, "status": 1}, nil)
	assert.Contains(t, sameValue.Body.String(), `"success":true`, "设为当前相同的 status 也要成功")

	var reloaded model.Model
	require.NoError(t, db.Where("id = ?", existing.Id).First(&reloaded).Error)
	assert.Equal(t, 1, reloaded.Status)
}
