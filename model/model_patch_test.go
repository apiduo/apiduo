package model

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyPatchTouchesOnlyGivenFields(t *testing.T) {
	mi := &Model{
		ModelName:    "acme-pro",
		Description:  "old",
		Capabilities: "streaming,vision",
		Kind:         "model",
		License:      "open",
	}
	require.NoError(t, mi.ApplyPatch(map[string]any{"description": "new"}))
	assert.Equal(t, "new", mi.Description)
	// 其余字段必须原样保留：这正是 PUT 整体更新最容易踩的坑。
	assert.Equal(t, "streaming,vision", mi.Capabilities)
	assert.Equal(t, "open", mi.License)
	assert.Equal(t, "model", mi.Kind)
	assert.Equal(t, "acme-pro", mi.ModelName)
}

func TestApplyPatchAcceptsArrayAndCSV(t *testing.T) {
	mi := &Model{}
	require.NoError(t, mi.ApplyPatch(map[string]any{
		"capabilities":      []any{"streaming", " vision "},
		"input_modalities":  "text, image",
		"output_modalities": []any{},
	}))
	assert.Equal(t, "streaming,vision", mi.Capabilities)
	assert.Equal(t, "text,image", mi.InputModalities)
	assert.Equal(t, "", mi.OutputModalities)
}

func TestApplyPatchRejectsUnknownFieldAndWrongType(t *testing.T) {
	mi := &Model{}
	err := mi.ApplyPatch(map[string]any{"model_name": "renamed"})
	require.Error(t, err, "model_name 是路由键，只能走整体更新")
	assert.Contains(t, err.Error(), "not patchable")

	err = mi.ApplyPatch(map[string]any{"context_length": "128000"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expected an integer")

	err = mi.ApplyPatch(map[string]any{})
	require.Error(t, err)
}

func TestPatchNamedRejectsRename(t *testing.T) {
	db := modelContractDB(t)
	row := Model{ModelName: "demo", Description: "keep"}
	require.NoError(t, row.Insert())
	stale := row
	row.ModelName = "Demo"
	require.NoError(t, row.Update())
	patch := map[string]any{"description": "changed"}
	require.ErrorIs(t, stale.ValidatePatchNamed("demo", patch), ErrModelNameChanged)
	require.ErrorIs(t, stale.PatchNamed("demo", patch), ErrModelNameChanged)
	require.NoError(t, stale.ValidatePatchNamed("Demo", patch))
	var saved Model
	require.NoError(t, db.First(&saved, row.Id).Error)
	assert.Equal(t, "Demo", saved.ModelName)
	assert.Equal(t, "keep", saved.Description)
}

func TestUpsertModelMetaByName(t *testing.T) {
	db := modelContractDB(t)
	patch := map[string]any{"description": "keep", "status": 0, "sync_official": 0}
	_, _, err := UpsertModelMetaByName("demo", patch, false)
	require.ErrorIs(t, err, ErrModelContractModelNotFound)
	_, _, err = UpsertModelMetaByName("demo", nil, true)
	require.EqualError(t, err, "patch is empty")

	created, action, err := UpsertModelMetaByName(" demo ", patch, true)
	require.NoError(t, err)
	assert.Equal(t, "created", action)
	assert.Positive(t, created.Id)
	assert.Equal(t, "demo", created.ModelName)
	assert.Equal(t, "model", created.Kind)
	assert.Positive(t, created.CreatedTime)
	assert.Equal(t, created.CreatedTime, created.UpdatedTime)
	assert.Zero(t, created.Status)
	assert.Zero(t, created.SyncOfficial)
	saved, err := GetModelByName("demo")
	require.NoError(t, err)
	assert.Equal(t, created, saved)

	updated, action, err := UpsertModelMetaByName("demo", map[string]any{"sync_official": 1, "license": "open"}, false)
	require.NoError(t, err)
	assert.Equal(t, "updated", action)
	assert.Equal(t, created.Id, updated.Id)
	assert.Equal(t, "keep", updated.Description)
	assert.Equal(t, "open", updated.License)
	assert.Equal(t, 1, updated.SyncOfficial)
	assert.Zero(t, updated.Status)
	saved, err = GetModelByName("demo")
	require.NoError(t, err)
	assert.Equal(t, updated, saved)

	require.NoError(t, db.Delete(updated).Error)
	recreated, action, err := UpsertModelMetaByName("demo", map[string]any{"status": 1}, true)
	require.NoError(t, err)
	assert.Equal(t, "created", action)
	assert.NotEqual(t, created.Id, recreated.Id)
	assert.Empty(t, recreated.Description)
	assert.Equal(t, 1, recreated.Status)
	assert.Zero(t, recreated.SyncOfficial)
}

func TestUpsertModelMetaConcurrentCreate(t *testing.T) {
	db := modelContractDB(t)
	patches := []map[string]any{{"description": "one"}, {"license": "open"}}
	var actions [2]string
	var errs [2]error
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range patches {
		wg.Go(func() {
			<-start
			_, actions[i], errs[i] = UpsertModelMetaByName("same", patches[i], true)
		})
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.ElementsMatch(t, []string{"created", "updated"}, actions[:])
	var rows []Model
	require.NoError(t, db.Where("model_name = ?", "same").Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, "one", rows[0].Description)
	assert.Equal(t, "open", rows[0].License)
}
