package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// The admin API used to offer only a full-object PUT: a caller had to GET the
// row, merge, and send everything back, and any field it forgot was written
// empty. That is a poor fit for an agent or a script that wants to change one
// description, and it is how capabilities get wiped by accident. These handlers
// exist so the common case — "set these fields on that row" — is one request.

// Only validation errors can be included in per-item failures. Driver errors
// may expose table names, SQL and connection details.
func modelPatchError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return gorm.ErrRecordNotFound
	}
	if errors.Is(err, model.ErrModelNameChanged) {
		return model.ErrModelNameChanged
	}
	for _, prefix := range []string{
		"field \"", "patch is empty", "invalid endpoints:", "endpoint ", "endpoints must ",
		"invalid endpoint ", "invalid metadata matching rule", "invalid catalog visibility", "sync_official must ",
		"sort_order must ", "context_length and ", "input_modalities contains ", "output_modalities contains ", "capabilities contains ",
		"license contains ", "kind contains ", "release_date must ", "sunset_date must ", "new_promo_", "alias_of ", "model \"",
		"select a saved vendor", "vendor does not exist", "Model name already exists",
		"Model name cannot be empty", "Model name must not exceed ",
	} {
		if strings.HasPrefix(err.Error(), prefix) {
			return err
		}
	}
	common.SysError(common.LogText("model metadata update failed: %v", err))
	return errors.New("Model metadata update failed")
}

// PatchModelMeta updates only the fields present in the body.
//
// Validation runs on the merged row in the write transaction, so a patch that would
// break an enum, the alias graph, or the vendor reference fails exactly where
// the console save would.
func PatchModelMeta(c *gin.Context) {
	invalid := gin.H{"code": "MODEL_PATCH_INVALID"}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorStatus(c, http.StatusOK, errors.New("invalid model id"), invalid)
		return
	}
	var patch map[string]any
	if err := c.ShouldBindJSON(&patch); err != nil {
		common.ApiErrorStatus(c, http.StatusOK, err, invalid)
		return
	}
	if len(patch) == 0 {
		common.ApiErrorStatus(c, http.StatusOK, errors.New("request body must contain at least one field"), invalid)
		return
	}

	mi := model.Model{Id: id}
	if err := mi.Patch(patch); err != nil {
		status := http.StatusOK
		if strings.HasPrefix(err.Error(), "new_promo_") {
			status = http.StatusBadRequest
		}
		common.ApiErrorStatus(c, status, modelPatchError(err), invalid)
		return
	}
	model.RefreshPricing()
	if err := enrichModels([]*model.Model{&mi}); err != nil {
		common.ApiErrorStatus(c, http.StatusOK, modelPatchError(err), invalid)
		return
	}
	common.ApiSuccess(c, &mi)
}

const modelBatchPatchLimit = 200

type strictBool bool

func (b *strictBool) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "true":
		*b = true
	case "false":
		*b = false
	default:
		return errors.New("expected a JSON boolean")
	}
	return nil
}

type modelBatchPatchRequest struct {
	IDs        []int          `json:"ids"`
	ModelNames []string       `json:"model_names"`
	DryRun     strictBool     `json:"dry_run"`
	Patch      map[string]any `json:"patch"`
}

// BatchPatchModelMeta applies one patch to many rows.
//
// Classification work (license, kind, capabilities) arrives as "these 40 names
// get the same values", which used to mean 40 GET+PUT pairs. Failures are
// reported per row instead of aborting: one bad alias should not discard the
// other 39 updates, and the caller can retry just the failures.
func BatchPatchModelMeta(c *gin.Context) {
	var req modelBatchPatchRequest
	if err := common.DecodeJsonStrict(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	if len(req.IDs) == 0 && len(req.ModelNames) == 0 {
		common.ApiErrorMsg(c, "ids or model_names must not be empty")
		return
	}
	if len(req.Patch) == 0 {
		common.ApiErrorMsg(c, "patch must not be empty")
		return
	}

	type failure struct {
		ID        int    `json:"id"`
		ModelName string `json:"model_name"`
		Error     string `json:"error"`
	}
	type target struct {
		id   int
		name string
	}
	failed := make([]failure, 0)
	var targets []target
	index := make(map[int]int)
	for _, id := range req.IDs {
		if _, seen := index[id]; !seen {
			index[id] = len(targets)
			targets = append(targets, target{id: id})
		}
	}
	names := make([]string, 0)
	seenNames := make(map[string]bool)
	for _, name := range req.ModelNames {
		if !seenNames[name] {
			seenNames[name] = true
			names = append(names, name)
		}
	}
	tooMany := "ids and model_names must contain at most " + strconv.Itoa(modelBatchPatchLimit) + " distinct entries"
	if len(targets) > modelBatchPatchLimit || len(names) > modelBatchPatchLimit {
		common.ApiErrorMsg(c, tooMany)
		return
	}
	if len(names) > 0 {
		var matches []model.Model
		if err := model.DB.Select("id", "model_name").Where("model_name IN ?", names).Find(&matches).Error; err != nil {
			common.ApiErrorMsg(c, "Failed to look up models")
			return
		}
		byName := make(map[string]int, len(matches))
		for _, m := range matches {
			byName[m.ModelName] = m.Id
		}
		for _, name := range names {
			id, ok := byName[name]
			if !ok || name == "" {
				failed = append(failed, failure{ModelName: name, Error: "model not found"})
				continue
			}
			if i, seen := index[id]; seen {
				targets[i].name = name
				continue
			}
			index[id] = len(targets)
			targets = append(targets, target{id: id, name: name})
		}
	}
	if len(targets)+len(failed) > modelBatchPatchLimit {
		common.ApiErrorMsg(c, tooMany)
		return
	}
	dryRun := bool(req.DryRun)
	updated := make([]int, 0, len(targets))
	for _, item := range targets {
		id := item.id
		if id <= 0 {
			failed = append(failed, failure{ID: id, Error: "invalid model id"})
			continue
		}
		mi := model.Model{Id: id, ModelName: item.name}
		var err error
		switch {
		case item.name != "" && dryRun:
			err = mi.ValidatePatchNamed(item.name, req.Patch)
		case item.name != "":
			err = mi.PatchNamed(item.name, req.Patch)
		case dryRun:
			err = mi.ValidatePatch(req.Patch)
		default:
			err = mi.Patch(req.Patch)
		}
		if err != nil {
			failed = append(failed, failure{ID: id, ModelName: mi.ModelName, Error: modelPatchError(err).Error()})
			continue
		}
		updated = append(updated, id)
	}
	if !dryRun && len(updated) > 0 {
		model.RefreshPricing()
	}
	common.ApiSuccess(c, gin.H{
		"updated": updated,
		"failed":  failed,
		"dry_run": dryRun,
	})
}

// GetModelPatchSchema describes what PATCH and the batch endpoint accept.
//
// An agent should not have to read Go source to learn the enums, and a stale
// prompt is worse than no prompt. This endpoint is the single place the rules
// are published; it is cheap, static, and linked from the docs.
func GetModelPatchSchema(c *gin.Context) {
	fields := make([]gin.H, 0, len(model.PatchableModelFields))
	for _, name := range model.PatchFieldNames() {
		entry := gin.H{"name": name, "type": model.PatchableModelFields[name]}
		switch name {
		case "capabilities":
			entry["values"] = model.AllowedModelCapabilities()
		case "input_modalities", "output_modalities":
			entry["values"] = model.AllowedModelModalities()
		case "kind":
			entry["values"] = model.AllowedModelKinds()
		case "license":
			entry["values"] = model.AllowedModelLicenses()
			entry["clear"] = ""
		case "status", "sync_official":
			entry["values"] = []int{0, 1}
		case "endpoints":
			entry["format"] = "JSON object or encoded JSON object string, mapping endpoint types to paths or {path, method}"
			entry["example"] = gin.H{"openai": "/v1/chat/completions"}
			entry["clear"] = ""
		case "sort_order":
			entry["format"] = "integer"
			entry["minimum"] = 0
			entry["maximum"] = 999999
		case "auto_retire_pinned":
			entry["values"] = []bool{true, false}
		case "new_promo_kind":
			entry["values"] = []string{"", "none", "discount"}
			entry["clear"] = ""
		case "new_promo_factor":
			// 0 清除自定义系数，非零折扣必须满足最小值。
			entry["minimum"], entry["maximum"], entry["clear"] = lifecycle.MinPromoFactor, 1, 0
		case "new_promo_days":
			entry["minimum"], entry["maximum"] = 0, 366
		case "release_date", "sunset_date":
			entry["format"] = "YYYY-MM-DD"
		}
		fields = append(fields, entry)
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"fields":   fields,
		"limits":   gin.H{"batch": modelBatchPatchLimit, "upsert_patch": "same as PATCH /api/models/:id"},
		"workflow": modelAuthoringWorkflow(),
		"contract": gin.H{
			"templates": "GET /api/apiduo/model-contracts/templates",
			"read":      "GET /api/apiduo/model-contracts?model_id=<id>",
			"preview":   "POST /api/apiduo/model-contracts/preview",
			"save":      "PUT /api/apiduo/model-contracts/:modelId",
			"delete":    "DELETE /api/apiduo/model-contracts/:modelId",
			"gaps":      "GET /api/apiduo/model-authoring/gaps",
			"guide":     "GET /api/apiduo/model-authoring/guide",
		},
		"endpoints": gin.H{
			"list":   "GET /api/models/?p=1&page_size=100",
			"search": "GET /api/models/search?keyword=<name>",
			"read":   "GET /api/models/:id",
			"patch":  "PATCH /api/models/:id {\"field\": value, ...}",
			"batch":  `POST /api/models/batch {"ids": [1,2], "model_names": ["..."], "patch": {"license": "open"}, "dry_run": true} (ids or model_names or both, dry_run optional)`,
			"upsert": `POST /api/models/upsert {"model_name": "...", "patch": {...}, "create_if_missing": true}`,
		},
		"examples": []gin.H{
			{
				"why":  "classify one model",
				"call": `PATCH /api/models/42 {"license":"open","kind":"model"}`,
			},
			{
				"why":  "mark a batch of search/image tools",
				"call": `POST /api/models/batch {"ids":[7,8],"patch":{"kind":"tool"}}`,
			},
			{
				"why":  "fill catalog text for one model",
				"call": `PATCH /api/models/42 {"description":"...","capabilities":["streaming","vision"],"context_length":128000}`,
			},
		},
	}})
}
