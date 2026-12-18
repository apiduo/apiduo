package controller

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/gin-gonic/gin"
)

// The contract is documented in docs/apiduo/agent-model-plaza-api.md.

func loadModelsForScenes() ([]model.Model, error) {
	catalog, err := model.GetModelCatalog()
	if err != nil {
		return nil, err
	}
	return model.PlazaSceneCatalogModels(catalog), nil
}

func plazaSceneLimits() gin.H {
	return gin.H{
		"scenes":      console_setting.MaxPlazaScenes,
		"conditions":  console_setting.MaxPlazaSceneConditions,
		"label_runes": console_setting.MaxPlazaSceneLabelRunes,
		"order":       console_setting.MaxPlazaSceneOrder,
		"batch":       model.PlazaSceneBatchLimit,
	}
}

func plazaSceneEndpoints() gin.H {
	return gin.H{
		"read":    "GET /api/models/scenes",
		"replace": `PUT /api/models/scenes {"scenes":[],"order":[]}`,
		"schema":  "GET /api/models/scenes/schema",
		"create":  `POST /api/models/scenes {"id":"open-weight","label":"Open weights","conditions":[{"field":"license","op":"eq","value":"open"}]}`,
		"patch":   `PATCH /api/models/scenes/:id {"enabled":false}`,
		"batch":   `POST /api/models/scenes/batch {"items":[{"id":"audio","patch":{"enabled":false}}]}`,
		"order":   `PUT /api/models/scenes/order {"order":["all","tool","code"]}`,
		"delete":  "DELETE /api/models/scenes/:id",
		"catalog": "GET /api/models",
	}
}

// GetPlazaScenes returns the merged scene list plus the raw stored value.
//
// `scenes` is what the plaza would render: built-in defaults, stored overrides,
// explicit order, and a live match count. `raw` is the stored JSON, for callers
// that want to reason about overrides exactly.
func GetPlazaScenes(c *gin.Context) {
	models, err := loadModelsForScenes()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writePlazaSceneView(c, model.CurrentPlazaSceneSettingView(), models)
}

func ReplacePlazaScenes(c *gin.Context) {
	var draft console_setting.PlazaSceneSetting
	if err := c.ShouldBindJSON(&draft); err != nil {
		common.ApiError(c, err)
		return
	}
	models, err := loadModelsForScenes()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.ReplacePlazaScenes(draft); err != nil {
		common.ApiError(c, err)
		return
	}
	writePlazaSceneView(c, model.CurrentPlazaSceneSettingView(), models)
}

func writePlazaSceneView(c *gin.Context, view model.PlazaSceneSettingView, models []model.Model) {
	scenes := view.EffectiveScenes(models)
	order := make([]string, 0, len(scenes))
	for _, scene := range scenes {
		order = append(order, scene.ID)
	}
	common.ApiSuccess(c, gin.H{
		"scenes":      scenes,
		"order":       order,
		"raw":         view,
		"builtin_ids": console_setting.BuiltinPlazaSceneIDs(),
		"limits":      plazaSceneLimits(),
		"endpoints":   plazaSceneEndpoints(),
	})
}

// GetPlazaSceneSchema publishes the condition language and the shipped scenes.
//
// An agent should not have to read Go or TypeScript to learn which fields,
// operators, values and icons exist. This is the single place those rules are
// published; the writer validates against the same tables.
func GetPlazaSceneSchema(c *gin.Context) {
	ops := console_setting.SceneFieldOps()
	fields := make([]gin.H, 0, len(ops))
	for _, name := range console_setting.SceneFieldNames() {
		entry := gin.H{"name": name, "ops": ops[name], "type": "string"}
		switch name {
		case "kind":
			entry["values"] = model.AllowedModelKinds()
		case "license":
			entry["values"] = model.AllowedModelLicenses()
		case "capabilities":
			entry["type"] = "csv"
			entry["values"] = model.AllowedModelCapabilities()
		case "input_modalities", "output_modalities":
			entry["type"] = "csv"
			entry["values"] = model.AllowedModelModalities()
		case "tags":
			entry["type"] = "csv"
			entry["note"] = "matches any tag on models.tags"
		case "context_length":
			entry["type"] = "number"
			entry["unit"] = "tokens"
		case "release_days":
			entry["type"] = "number"
			entry["unit"] = "days"
		}
		fields = append(fields, entry)
	}

	builtins := make([]gin.H, 0, len(console_setting.BuiltinPlazaScenes))
	for _, scene := range console_setting.BuiltinPlazaScenes {
		// An empty condition list is a real answer (`all` matches everything),
		// not a missing one: serialize [] rather than null so an agent can
		// iterate without a nil check.
		conditions := scene.Conditions
		if conditions == nil {
			conditions = []console_setting.PlazaSceneCondition{}
		}
		builtins = append(builtins, gin.H{
			"id":         scene.ID,
			"label":      scene.Label,
			"icon":       scene.Icon,
			"conditions": conditions,
		})
	}

	common.ApiSuccess(c, gin.H{
		"fields":         fields,
		"icons":          console_setting.SceneIconNames(),
		"builtin_scenes": builtins,
		"limits":         plazaSceneLimits(),
		"endpoints":      plazaSceneEndpoints(),
		"examples": []gin.H{
			{
				"why":  "hide the audio chip without deleting it",
				"call": `PATCH /api/models/scenes/audio {"enabled":false}`,
			},
			{
				"why":  "rename a built-in scene",
				"call": `PATCH /api/models/scenes/code {"label":"编码"}`,
			},
			{
				"why":  "add a custom scene for open-weight models",
				"call": `POST /api/models/scenes {"id":"open-weight","label":"开源权重","icon":"sparkles","conditions":[{"field":"license","op":"eq","value":"open"}]}`,
			},
			{
				"why":  "put tools first",
				"call": `PUT /api/models/scenes/order {"order":["all","tool","code"]}`,
			},
			{
				"why":  "hide several chips in one request",
				"call": `POST /api/models/scenes/batch {"items":[{"id":"audio","patch":{"enabled":false}},{"id":"new","patch":{"enabled":false}}]}`,
			},
		},
	})
}

// effectivePlazaScene returns one scene after a write, with a fresh match count.
func effectivePlazaScene(id string) (*model.EffectivePlazaScene, error) {
	models, err := loadModelsForScenes()
	if err != nil {
		return nil, err
	}
	for _, scene := range model.EffectivePlazaScenes(models) {
		if scene.ID == id {
			found := scene
			return &found, nil
		}
	}
	return nil, nil
}

// PatchPlazaSceneMeta updates only the fields present in the body.
func PatchPlazaSceneMeta(c *gin.Context) {
	id := c.Param("id")
	var patch model.PlazaScenePatch
	if err := c.ShouldBindJSON(&patch); err != nil {
		common.ApiError(c, err)
		return
	}
	if _, err := model.PatchPlazaScene(id, patch); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	scene, err := effectivePlazaScene(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if scene == nil {
		common.ApiErrorMsg(c, "scene was written but cannot be read back")
		return
	}
	common.ApiSuccess(c, gin.H{"scene": scene})
}

// CreatePlazaScene adds a custom scene.
func CreatePlazaScene(c *gin.Context) {
	var scene console_setting.PlazaSceneConfig
	if err := c.ShouldBindJSON(&scene); err != nil {
		common.ApiError(c, err)
		return
	}
	created, err := model.CreatePlazaScene(scene)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	effective, err := effectivePlazaScene(created.ID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if effective == nil {
		common.ApiErrorMsg(c, "scene was created but cannot be read back")
		return
	}
	common.ApiSuccess(c, gin.H{"scene": effective})
}

// DeletePlazaSceneMeta removes a custom scene or hides a built-in one.
func DeletePlazaSceneMeta(c *gin.Context) {
	id := c.Param("id")
	hidden, err := model.DeletePlazaScene(id)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	common.ApiSuccess(c, gin.H{
		"id":      id,
		"hidden":  hidden,
		"deleted": !hidden,
	})
}

// SetPlazaSceneOrder rewrites the display order. Unlisted ids keep their
// relative position at the end.
func SetPlazaSceneOrder(c *gin.Context) {
	var request struct {
		Order []string `json:"order"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	order, err := model.SetPlazaSceneOrder(request.Order)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	common.ApiSuccess(c, gin.H{"order": order})
}

// BatchPatchPlazaScenes applies several patches in one save.
func BatchPatchPlazaScenes(c *gin.Context) {
	var request struct {
		Items []model.PlazaScenePatchItem `json:"items"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	if len(request.Items) == 0 {
		common.ApiErrorMsg(c, "items must not be empty")
		return
	}
	if len(request.Items) > model.PlazaSceneBatchLimit {
		common.ApiErrorMsg(c, "items must contain at most "+strconv.Itoa(model.PlazaSceneBatchLimit)+" entries")
		return
	}
	updated, failed, err := model.ApplyPlazaScenePatches(request.Items)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"updated": updated, "failed": failed})
}
