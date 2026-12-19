package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/gin-gonic/gin"
)

func GetModelContractTemplates(c *gin.Context) {
	common.ApiSuccess(c, gin.H{"templates": modelregistry.ListTemplates()})
}

func contractError(c *gin.Context, err error) {
	var conflict *model.ModelContractConflictError
	var invalid *model.ModelContractInvalidError
	switch {
	case errors.Is(err, model.ErrModelContractModelNotFound):
		common.ApiErrorStatus(c, http.StatusNotFound, err, gin.H{"code": "MODEL_NOT_FOUND"})
	case errors.Is(err, model.ErrModelContractModelNotConcrete):
		common.ApiErrorStatus(c, http.StatusBadRequest, err, gin.H{"code": "MODEL_NOT_CONCRETE"})
	case errors.As(err, &conflict):
		common.ApiErrorStatus(c, http.StatusConflict, conflict, gin.H{"code": "MODEL_CONTRACT_CONFLICT", "current_revision": conflict.CurrentRevision})
	case errors.As(err, &invalid):
		if len(invalid.Issues) > 0 && invalid.Issues[0].Code == "TEMPLATE_NOT_FOUND" {
			common.ApiErrorStatus(c, http.StatusNotFound, errors.New("Template not found"), gin.H{"code": "TEMPLATE_NOT_FOUND"})
			return
		}
		common.ApiErrorStatus(c, http.StatusBadRequest, invalid, gin.H{"code": "MODEL_CONTRACT_INVALID", "errors": invalid.Issues})
	default:
		common.SysError(common.LogText("model contract request failed: %v", err))
		common.ApiErrorStatus(c, http.StatusInternalServerError, errors.New("Model contract request failed"), gin.H{"code": "INTERNAL_ERROR"})
	}
}

func contractBadRequest(c *gin.Context) {
	common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid request"), gin.H{"code": "INVALID_REQUEST"})
}

func contractModelID(c *gin.Context, id int, name string) int {
	if id > 0 {
		return id
	}
	if name == "" || id < 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Provide model_id or model_name"), gin.H{"code": "MODEL_ID_REQUIRED"})
		return 0
	}
	m, err := model.GetModelByName(name)
	if err != nil {
		contractError(c, err)
		return 0
	}
	return m.Id
}

func GetModelContract(c *gin.Context) {
	id, err := strconv.Atoi(c.DefaultQuery("model_id", "0"))
	if err != nil {
		contractBadRequest(c)
		return
	}
	id = contractModelID(c, id, c.Query("model_name"))
	if id == 0 {
		return
	}
	respondModelContract(c, id)
}

func respondModelContract(c *gin.Context, id int) {
	v, err := model.ResolveModelContract(id)
	if err != nil {
		contractError(c, err)
		return
	}
	common.ApiSuccess(c, v)
}

type modelContractRequest struct {
	ModelID          int               `json:"model_id"`
	ModelName        string            `json:"model_name"`
	Template         string            `json:"template"`
	Delta            common.RawMessage `json:"delta"`
	ExpectedRevision *int64            `json:"expected_revision"`
}

func PreviewModelContract(c *gin.Context) {
	var req modelContractRequest
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid JSON request"), gin.H{"code": "DELTA_INVALID_JSON"})
		return
	}
	id := contractModelID(c, req.ModelID, req.ModelName)
	if id == 0 {
		return
	}
	v, err := model.PreviewModelContract(id, req.Template, string(req.Delta))
	if err != nil {
		var invalid *model.ModelContractInvalidError
		if errors.As(err, &invalid) && len(invalid.Issues) > 0 {
			switch invalid.Issues[0].Code {
			case "DELTA_INVALID_JSON":
				common.ApiErrorStatus(c, http.StatusBadRequest, invalid.Issues[0], gin.H{"code": "DELTA_INVALID_JSON"})
				return
			case "TEMPLATE_NOT_FOUND":
			default:
				common.ApiSuccess(c, gin.H{"valid": false, "errors": invalid.Issues})
				return
			}
		}
		contractError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"valid": true, "errors": []modelregistry.Issue{}, "template_id": v.TemplateID, "effective": v.Effective,
		"projections": gin.H{"json_schema": v.JSONSchema, "example": v.Example, "mcp_parameters": v.MCPParameters}})
}

func PutModelContract(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("modelId"))
	var req modelContractRequest
	if err != nil || id <= 0 || common.DecodeJsonBody(c.Request.Body, &req) != nil || req.ExpectedRevision == nil || *req.ExpectedRevision < 0 {
		contractBadRequest(c)
		return
	}
	if _, err := model.SaveModelContract(id, *req.ExpectedRevision, req.Template, string(req.Delta)); err != nil {
		contractError(c, err)
		return
	}
	respondModelContract(c, id)
}

func DeleteModelContract(c *gin.Context) {
	id, idErr := strconv.Atoi(c.Param("modelId"))
	rev, err := strconv.ParseInt(c.DefaultQuery("expected_revision", "0"), 10, 64)
	if idErr != nil || id <= 0 || err != nil || rev < 0 {
		contractBadRequest(c)
		return
	}
	if err := model.DeleteModelContract(id, rev); err != nil {
		contractError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"deleted": true})
}

func GetModelAuthoringGaps(c *gin.Context) {
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if limitErr != nil || limit < 1 || limit > 200 || err != nil || offset < 0 {
		contractBadRequest(c)
		return
	}
	filter := c.Query("template")
	var models []model.Model
	if err := model.DB.Select("id", "model_name", "endpoints").Where("status = ? AND name_rule = ? AND (alias_of = ? OR alias_of IS NULL)", 1, model.NameRuleExact, "").Order("id").Find(&models).Error; err != nil {
		contractError(c, err)
		return
	}
	rows, err := model.ListModelContracts()
	if err != nil {
		contractError(c, err)
		return
	}
	contracts := make(map[int]model.ModelContract, len(rows))
	for _, row := range rows {
		contracts[row.ModelId] = row
	}
	total := 0
	items := make([]gin.H, 0, limit)
	for i := range models {
		m := &models[i]
		endpoints := m.ContractEndpointTypes(model.GetModelSupportEndpointTypes(m.ModelName))
		row, found := contracts[m.Id]
		if found && !row.Outdated() {
			continue
		}
		// An outdated contract suggests the latest version of the operation it
		// pins, so the agent keeps the stored delta and only bumps the template.
		var tpl modelregistry.Template
		if found {
			if op, _, ok := modelregistry.SplitTemplateID(row.Template); ok {
				if latest, exists := modelregistry.LatestForOperation(op); exists {
					tpl = latest
				}
			}
			if tpl.ID == "" {
				tpl, _ = modelregistry.GetTemplate(row.Template)
			}
		}
		if tpl.ID == "" {
			var ok bool
			tpl, ok = modelregistry.DeriveTemplate(endpoints)
			if !ok {
				continue
			}
		}
		if filter != "" && filter != tpl.Operation && filter != tpl.ID {
			continue
		}
		total++
		if total <= offset || len(items) >= limit {
			continue
		}
		severity, hint := "missing", "No per-model delta stored; the template applies implicitly. Add a delta only when this model narrows the template."
		var delta any = gin.H{}
		if found {
			severity, hint = "outdated", "A newer template version is available. Preview the stored delta before upgrading."
			delta = common.RawMessage(row.Delta)
		}
		items = append(items, gin.H{"model_id": m.Id, "model_name": m.ModelName, "endpoint_types": endpoints, "template_id": tpl.ID, "operation": tpl.Operation,
			"contract_revision": row.Revision, "gaps": []gin.H{{"field": "contract", "severity": severity, "hint": hint}},
			"suggested_request": gin.H{"template": tpl.ID, "delta": delta}})
	}
	common.ApiSuccess(c, gin.H{"total": total, "limit": limit, "offset": offset, "items": items})
}

func modelAuthoringWorkflow() []gin.H {
	return []gin.H{
		{"step": 1, "action": "Read the field schema and enums", "request": `GET /api/models/schema`},
		{"step": 2, "action": "List templates", "request": `GET /api/apiduo/model-contracts/templates`},
		{"step": 3, "action": "Find models missing a contract or metadata", "request": `GET /api/apiduo/model-authoring/gaps?limit=20`},
		{"step": 4, "action": "Read the current contract", "request": `GET /api/apiduo/model-contracts?model_id=<id>`},
		{"step": 5, "action": "Dry-run the delta", "request": `POST /api/apiduo/model-contracts/preview`},
		{"step": 6, "action": "Save with the revision you read", "request": `PUT /api/apiduo/model-contracts/<id> {"expected_revision":N,"template":"images.generate@1","delta":{...}}`},
		{"step": 7, "action": "Fill catalog metadata in bulk", "request": `POST /api/models/batch {"model_names":["..."],"patch":{...},"dry_run":true}`},
	}
}

func GetModelAuthoringGuide(c *gin.Context) {
	common.ApiSuccess(c, gin.H{
		"workflow": modelAuthoringWorkflow(),
		"endpoints": gin.H{
			"schema":           "GET /api/models/schema",
			"templates":        "GET /api/apiduo/model-contracts/templates",
			"read_contract":    "GET /api/apiduo/model-contracts?model_id=<id>",
			"preview_contract": "POST /api/apiduo/model-contracts/preview",
			"save_contract":    "PUT /api/apiduo/model-contracts/<id>",
			"delete_contract":  "DELETE /api/apiduo/model-contracts/<id>?expected_revision=<rev>",
			"gaps":             "GET /api/apiduo/model-authoring/gaps",
			"batch_metadata":   "POST /api/models/batch",
			"upsert_metadata":  "POST /api/models/upsert",
			"guide":            "GET /api/apiduo/model-authoring/guide",
		},
		"rules": []string{
			"A delta only narrows the template: enum subset, tighter min/max/max_items/max_chars, optional to required, default and note.",
			"To add a model-specific parameter that the template does not declare, include its type on the param.",
			"Contracts bind concrete models (name_rule=0); aliases inherit the primary model's contract unless they store their own.",
			"Never put pricing into a contract; pricing stays in the existing model pricing endpoints.",
			"New endpoints answer with real HTTP status codes: 400 invalid, 404 unknown model or template, 409 MODEL_CONTRACT_CONFLICT with current_revision.",
			"PAT scopes: model:read for reads and preview; model:write for saving or deleting contracts, batch metadata and upsert.",
		},
		"docs": "docs/apiduo/model-contracts.md",
		"examples": []gin.H{
			{"why": "narrow n and size for one model", "call": `PUT /api/apiduo/model-contracts/42 {"expected_revision":0,"template":"images.generate@1","delta":{"params":{"n":{"max":4},"size":{"enum":["1024x1024"]}}}}`},
			{"why": "classify metadata for many models without an id lookup", "call": `POST /api/models/batch {"model_names":["demo-a","demo-b"],"patch":{"kind":"model","license":"closed"},"dry_run":true}`},
		},
	})
}

func UpsertModelMeta(c *gin.Context) {
	var req struct {
		ModelName       string         `json:"model_name"`
		Patch           map[string]any `json:"patch"`
		CreateIfMissing bool           `json:"create_if_missing"`
	}
	invalid := gin.H{"code": "MODEL_UPSERT_INVALID"}
	if err := common.DecodeJsonBody(c.Request.Body, &req); err != nil {
		common.ApiErrorStatus(c, http.StatusOK, errors.New("Invalid request"), invalid)
		return
	}
	req.ModelName = strings.TrimSpace(req.ModelName)
	if req.ModelName == "" {
		common.ApiErrorStatus(c, http.StatusOK, errors.New("Model name cannot be empty"), invalid)
		return
	}
	m, err := model.GetModelByName(req.ModelName)
	action := "updated"
	switch {
	case errors.Is(err, model.ErrModelContractModelNotFound):
		if !req.CreateIfMissing {
			common.ApiErrorStatus(c, http.StatusOK, err, gin.H{"code": "MODEL_NOT_FOUND"})
			return
		}
		m = &model.Model{ModelName: req.ModelName}
		action = "created"
		if err = m.ApplyPatch(req.Patch); err == nil {
			err = m.Insert()
		}
	case err == nil:
		err = m.Patch(req.Patch)
	}
	if err != nil {
		common.ApiErrorStatus(c, http.StatusOK, modelPatchError(err), invalid)
		return
	}
	model.RefreshPricing()
	if err := enrichModels([]*model.Model{m}); err != nil {
		common.ApiErrorStatus(c, http.StatusOK, errors.New("Failed to read updated model"), invalid)
		return
	}
	common.ApiSuccess(c, gin.H{"action": action, "model": m})
}
