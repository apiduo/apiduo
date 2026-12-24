package controller

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// ApiduoImageAsyncTaskFetch answers GET /v1/images/generations/:task_id for a
// task submitted through the OpenAI image async shape.
//
// 一个任务只有一个终态，两种视图：
//
//	SUCCESS -> 标准 Images 响应 {task_id, created, data:[{url}]}，客户端直接把 data 当图片用；
//	其它    -> 任务状态视图 {task_id, status, progress}，客户端继续轮询。
//
// task_id 是权威字段：上游受理时回的就是这个名字，客户端从提交到轮询读同一个
// 键，不需要知道网关内部把它存成了什么。id 与它同值，只为已经按 id 解析的
// 客户端保留，新接入的不要依赖它。
//
// 失败也走状态视图而不是 HTTP 错误：轮询中的失败是任务的终态，不是这次查询
// 的错误，用 4xx/5xx 会让客户端的重试逻辑把「已经失败的任务」当成「查询失败」。
func ApiduoImageAsyncTaskFetch(c *gin.Context) {
	taskID := strings.TrimSpace(c.Param("task_id"))
	if taskID == "" {
		c.JSON(http.StatusBadRequest, apiduoImageAsyncErrorView("invalid_request", "task id is required"))
		return
	}
	userID := c.GetInt("id")
	// APIDUO:coding-plan-scope:BEGIN
	task, exists, err := model.GetScopedTask(c, userID, taskID)
	// APIDUO:coding-plan-scope:END
	if err != nil {
		c.JSON(http.StatusInternalServerError, apiduoImageAsyncErrorView("get_task_failed", err.Error()))
		return
	}
	// 只有高级异步渠道服务这个入口。别的平台的同号任务对客户端不可见，
	// 否则一次猜号就能读到别人的图像任务。
	if !exists || !task.ResultRetrievable() || !apiduoImageAsyncOwnsTask(task) {
		c.JSON(http.StatusNotFound, apiduoImageAsyncErrorView("task_not_found", "task not found"))
		return
	}

	code, view := apiduoImageAsyncView(task)
	c.JSON(code, view)
}

// apiduoImageAsyncView builds the body and the status code the Images async
// shape answers with.
//
// A running task is 202, a terminal one is 200: vendors implementing this shape
// answer their own poll half that way, and a client gating on 202 would read a
// finished request as still-pending. The failure word is "failure" and the id
// field is "task_id" for the same reason — those are the spellings the upstreams
// use, and a client should not have to accept two vocabularies.
// apiduoImageUsage 把这次任务实际计费的用量回给客户端。
//
// 图像协议的响应体里 usage 是计费依据（image-adapter §0.2），不能省。超分上游不回报
// 用量，tokens 是我们按像素折算出来的，所以这里回的是"我们照什么收了钱"，与账一致。
// 拿不到就返回 nil 而不是补零：0 会让人以为这次没计费。
func apiduoImageUsage(task *model.Task) gin.H {
	if task == nil || task.PrivateData.BillingContext == nil {
		return nil
	}
	snapshot := task.PrivateData.BillingContext.TieredSnapshot
	if snapshot == nil {
		return nil
	}
	tokens, ok := snapshot.UsageFacts["tokens"].(float64)
	if !ok || tokens <= 0 {
		return nil
	}
	count := int(math.Round(tokens))
	return gin.H{"generated_images": 1, "output_tokens": count, "total_tokens": count}
}

func apiduoImageAsyncView(task *model.Task) (int, gin.H) {
	created := task.CreatedAt
	if created == 0 {
		created = task.SubmitTime
	}
	switch task.Status {
	case model.TaskStatusSuccess:
		// APIDUO:task-image-artifact:BEGIN
		// 查询是异步交付的最后一跳：success 返回后客户端不会再查。后台批量
		// 路径的转存可能还没完成，这里同步补一次；已转存的命中 Covers 立即
		// 返回，未开转存的渠道链为空也立即返回。
		// 本地 worker 的转存可能与本请求并发：它先赢了条件更新时，本次 CAS
		// 会失败。helper 返回的是已经上传好的地址，两种情况都直接用它。
		delivered := service.PersistImageTaskResultURL(context.Background(), task)
		// APIDUO:task-image-artifact:END
		url := strings.TrimSpace(task.GetResultURL())
		if delivered != "" {
			url = delivered
		}
		if url == "" {
			return http.StatusOK, gin.H{
				"task_id": task.TaskID,
				"id":      task.TaskID,
				"created": created,
				"status":  "failure",
				"error": gin.H{
					"message": "upstream reported success without a result url",
					"code":    "empty_result",
				},
			}
		}
		// 终态必须带 status：客户端按 status 判定结束比「有没有 data」稳，
		// 否则永远到不了"完成"这一跳。词表与进行中/失败同一套（succeeded）。
		body := gin.H{
			"task_id": task.TaskID,
			"id":      task.TaskID,
			"object":  "image.generation",
			"created": created,
			"status":  apiduoImageAsyncStatus(task.Status),
			"data":    []gin.H{{"url": url}},
		}
		if usage := apiduoImageUsage(task); usage != nil {
			body["usage"] = usage
		}
		return http.StatusOK, body
	case model.TaskStatusFailure:
		// APIDUO:async-error-redact:BEGIN
		reason := strings.TrimSpace(task.PublicFailReason())
		// APIDUO:async-error-redact:END
		if reason == "" {
			reason = "the task failed"
		}
		return http.StatusOK, gin.H{
			"task_id": task.TaskID,
			"id":      task.TaskID,
			"object":  "image.generation",
			"created": created,
			"status":  "failure",
			"error": gin.H{
				"message": reason,
				"code":    "task_failed",
			},
		}
	default:
		view := gin.H{
			"task_id": task.TaskID,
			"id":      task.TaskID,
			"object":  "image.generation",
			"created": created,
			"status":  apiduoImageAsyncStatus(task.Status),
		}
		if progress := strings.TrimSpace(task.Progress); progress != "" {
			view["progress"] = progress
		}
		return http.StatusAccepted, view
	}
}

// apiduoImageAsyncOwnsTask reports whether this task belongs to the Images
// asynchronous entry.
//
// Two kinds do. A relayed task names its channel type as the platform, and only
// an advanced-async channel speaks this protocol. A locally executed task has no
// vendor platform at all — the gateway is the platform — and its only reason to
// exist is the promise this entry made, so excluding it would accept a
// submission and then answer every poll with 404.
func apiduoImageAsyncOwnsTask(task *model.Task) bool {
	if task == nil {
		return false
	}
	if task.ExecutionMode == model.TaskExecutionModeLocal {
		return true
	}
	return string(task.Platform) == strconv.Itoa(constant.ChannelTypeAdvancedAsync)
}

// apiduoImageAsyncStatus maps a gateway task status onto the words an image
// client polls for. Not started and queued are both "queued" from the client's
// point of view: neither has begun producing pixels.
//
// The words come from the upstreams that implement this shape, measured rather
// than guessed: a running task answers "in_progress", a failed one "failure",
// and a list row reports "succeeded". A successful *poll* answers no status at
// all — it answers {data, created}, and the presence of data is the terminal
// evidence — so the success branch here is only reachable if a caller maps a
// status it already knows is terminal.
func apiduoImageAsyncStatus(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusInProgress:
		return "in_progress"
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failure"
	default:
		return "queued"
	}
}

func apiduoImageAsyncErrorView(code, message string) gin.H {
	return gin.H{
		"error": gin.H{
			"message": message,
			"type":    "new_api_error",
			"code":    code,
		},
	}
}
