package controller

import (
	"net/http"
	// APIDUO:log-cleanup:BEGIN
	"net/url"
	// APIDUO:log-cleanup:END
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func CreateLogCleanupSystemTask(c *gin.Context) {
	// APIDUO:log-cleanup:BEGIN
	targetTimestamp, confirmed, ok := logCleanupParams(c, false)
	if !ok {
		return
	}
	task, err := service.StartLogCleanupTaskWithConfirmation(c.Request.Context(), targetTimestamp, confirmed)
	// APIDUO:log-cleanup:END
	if err != nil {
		common.ApiError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}

// APIDUO:log-cleanup:BEGIN
func logCleanupParams(c *gin.Context, estimate bool) (int64, bool, bool) {
	values, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false, false
	}
	for key, items := range values {
		if len(items) != 1 || key != "target_timestamp" && (estimate || key != "confirm") {
			common.ApiErrorT(c, "Invalid parameters")
			return 0, false, false
		}
	}
	raw := values.Get("target_timestamp")
	ts, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || raw[0] == '+' || !service.ValidLogCleanupTime(ts) {
		common.ApiErrorT(c, "Choose a past timestamp in Unix seconds.")
		return 0, false, false
	}
	switch values.Get("confirm") {
	case "", "0", "false":
		return ts, false, true
	case "1", "true":
		return ts, true, true
	default:
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false, false
	}
}

func EstimateLogCleanupSystemTask(c *gin.Context) {
	ts, _, ok := logCleanupParams(c, true)
	if !ok {
		return
	}
	estimate, err := service.EstimateLogCleanup(c.Request.Context(), ts)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, estimate)
}

// APIDUO:log-cleanup:END

func GetCurrentSystemTask(c *gin.Context) {
	taskType := c.Query("type")
	if taskType == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "type is required",
		})
		return
	}

	task, err := model.GetActiveSystemTask(taskType)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if task == nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data":    nil,
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}

func ListSystemTasks(c *gin.Context) {
	var query struct {
		model.SystemTaskFilter
		Offset int `form:"offset" binding:"gte=0"`
		Limit  int `form:"limit"`
	}
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid system task filters"})
		return
	}

	tasks, total, err := model.ListSystemTasks(query.SystemTaskFilter, query.Offset, query.Limit)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	responses := make([]model.SystemTaskResponse, 0, len(tasks))
	for _, task := range tasks {
		responses = append(responses, task.ToResponse())
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    responses,
		"total":   total,
	})
}

func DeleteSystemTaskHistory(c *gin.Context) {
	var filter model.SystemTaskFilter
	if err := c.ShouldBindQuery(&filter); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid system task filters"})
		return
	}
	deleted, err := model.DeleteSystemTaskHistory(filter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{"deleted_count": deleted},
	})
}

func GetSystemTask(c *gin.Context) {
	taskID := c.Param("task_id")
	if taskID == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "task id is required",
		})
		return
	}

	task, err := model.GetSystemTaskByTaskID(taskID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if task == nil {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"message": "task not found",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}
