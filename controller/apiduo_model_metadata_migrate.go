package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func PreviewModelMetadataMigration(c *gin.Context) {
	var req struct {
		Models []string `json:"models"`
	}
	if c.Request != nil && c.Request.Body != nil && c.Request.ContentLength != 0 {
		if err := common.DecodeJson(c.Request.Body, &req); err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, err, gin.H{"code": "INVALID_REQUEST"})
			return
		}
	}
	preview, err := model.PreviewMetadataMigration(req.Models)
	if err != nil {
		common.SysError(common.LogText("metadata migration preview failed: %v", err))
		common.ApiErrorStatus(c, http.StatusInternalServerError, err, gin.H{"code": "INTERNAL_ERROR"})
		return
	}
	common.ApiSuccess(c, preview)
}

func ApplyModelMetadataMigration(c *gin.Context) {
	var req struct {
		Items []model.MetadataMigrationApplyItem `json:"items"`
	}
	if c.Request == nil || c.Request.Body == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("items is required"), gin.H{"code": "INVALID_REQUEST"})
		return
	}
	if err := common.DecodeJsonStrict(c.Request.Body, &req); err != nil || len(req.Items) == 0 {
		if err == nil {
			err = errors.New("items must be a non-empty array")
		}
		common.ApiErrorStatus(c, http.StatusBadRequest, err, gin.H{"code": "INVALID_REQUEST"})
		return
	}
	applied, conflicts, validation, rollbackItems, err := model.ApplyMetadataMigration(req.Items)
	if err != nil {
		common.SysError(common.LogText("metadata migration apply failed: %v", err))
		common.ApiErrorStatus(c, http.StatusInternalServerError, err, gin.H{"code": "INTERNAL_ERROR"})
		return
	}
	status := http.StatusOK
	code := ""
	if len(conflicts) > 0 {
		status = http.StatusConflict
		code = "MODEL_CONTRACT_CONFLICT"
	} else if len(validation) > 0 {
		status = http.StatusBadRequest
		code = "MODEL_CONTRACT_INVALID"
	}
	if code != "" {
		common.ApiErrorStatus(c, status, errModelMetadataBatch(code), gin.H{
			"code": code, "applied": applied, "conflicts": conflicts, "errors": validation,
		})
		return
	}
	common.ApiSuccess(c, gin.H{"applied": applied, "count": len(applied), "rollback_items": rollbackItems})
}

type modelMetadataBatchErr string

func (e modelMetadataBatchErr) Error() string { return string(e) }

func errModelMetadataBatch(msg string) error { return modelMetadataBatchErr(msg) }
