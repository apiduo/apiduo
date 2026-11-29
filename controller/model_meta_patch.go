package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// The admin API used to offer only a full-object PUT: a caller had to GET the
// row, merge, and send everything back, and any field it forgot was written
// empty. That is a poor fit for an agent or a script that wants to change one
// description, and it is how capabilities get wiped by accident. These handlers
// exist so the common case — "set these fields on that row" — is one request.

// PatchModelMeta updates only the fields present in the body.
//
// Validation runs on the merged row through Model.Update, so a patch that would
// break an enum, the alias graph, or the vendor reference fails exactly where
// the console save would.
func PatchModelMeta(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "invalid model id")
		return
	}
	var patch map[string]any
	if err := c.ShouldBindJSON(&patch); err != nil {
		common.ApiError(c, err)
		return
	}
	if len(patch) == 0 {
		common.ApiErrorMsg(c, "request body must contain at least one field")
		return
	}

	var mi model.Model
	if err := model.DB.First(&mi, id).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := mi.ApplyPatch(patch); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	if err := mi.Update(); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RefreshPricing()
	if err := enrichModels([]*model.Model{&mi}); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, &mi)
}

const modelBatchPatchLimit = 200

type modelBatchPatchRequest struct {
	IDs   []int          `json:"ids"`
	Patch map[string]any `json:"patch"`
}

// BatchPatchModelMeta applies one patch to many rows.
//
// Classification work (license, kind, capabilities) arrives as "these 40 names
// get the same values", which used to mean 40 GET+PUT pairs. Failures are
// reported per row instead of aborting: one bad alias should not discard the
// other 39 updates, and the caller can retry just the failures.
func BatchPatchModelMeta(c *gin.Context) {
	var req modelBatchPatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if len(req.IDs) == 0 {
		common.ApiErrorMsg(c, "ids must not be empty")
		return
	}
	if len(req.IDs) > modelBatchPatchLimit {
		common.ApiErrorMsg(c, "ids must contain at most "+strconv.Itoa(modelBatchPatchLimit)+" entries")
		return
	}
	if len(req.Patch) == 0 {
		common.ApiErrorMsg(c, "patch must not be empty")
		return
	}

	type failure struct {
		ID        int    `json:"id"`
		ModelName string `json:"model_name,omitempty"`
		Error     string `json:"error"`
	}
	updated := make([]int, 0, len(req.IDs))
	failed := make([]failure, 0)
	for _, id := range req.IDs {
		if id <= 0 {
			failed = append(failed, failure{ID: id, Error: "invalid model id"})
			continue
		}
		var mi model.Model
		if err := model.DB.First(&mi, id).Error; err != nil {
			failed = append(failed, failure{ID: id, Error: err.Error()})
			continue
		}
		name := mi.ModelName
		if err := mi.ApplyPatch(req.Patch); err != nil {
			failed = append(failed, failure{ID: id, ModelName: name, Error: err.Error()})
			continue
		}
		if err := mi.Update(); err != nil {
			failed = append(failed, failure{ID: id, ModelName: name, Error: err.Error()})
			continue
		}
		updated = append(updated, id)
	}
	if len(updated) > 0 {
		model.RefreshPricing()
	}
	common.ApiSuccess(c, gin.H{
		"updated": updated,
		"failed":  failed,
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
		entry := gin.H{"name": name}
		switch name {
		case "capabilities":
			entry["type"] = "csv"
			entry["values"] = []string{
				"function_calling", "streaming", "vision", "json_mode",
				"structured_output", "reasoning", "system_prompt",
				"web_search", "code_interpreter", "caching", "embeddings",
			}
		case "input_modalities", "output_modalities":
			entry["type"] = "csv"
			entry["values"] = []string{"text", "image", "audio", "video", "file"}
		case "kind":
			entry["type"] = "string"
			entry["values"] = []string{"model", "tool", "file"}
		case "license":
			entry["type"] = "string"
			entry["values"] = []string{"open", "closed", ""}
		case "status", "sync_official":
			entry["type"] = "int"
			entry["values"] = []int{0, 1}
		case "context_length", "max_output_tokens", "vendor_id", "name_rule":
			entry["type"] = "int"
		case "release_date":
			entry["type"] = "string"
			entry["format"] = "YYYY-MM-DD"
		default:
			entry["type"] = "string"
		}
		fields = append(fields, entry)
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"fields": fields,
		"limits": gin.H{"batch": modelBatchPatchLimit},
		"endpoints": gin.H{
			"list":   "GET /api/models/?p=1&page_size=100",
			"search": "GET /api/models/search?keyword=<name>",
			"read":   "GET /api/models/:id",
			"patch":  "PATCH /api/models/:id {\"field\": value, ...}",
			"batch":  "POST /api/models/batch {\"ids\": [1,2], \"patch\": {\"license\": \"open\"}}",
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
