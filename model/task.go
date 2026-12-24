package model

/* APIDUO:task-lifecycle:BEGIN */
import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

/* APIDUO:task-lifecycle:END */

type TaskStatus string

func (t TaskStatus) ToVideoStatus() string {
	var status string
	switch t {
	case TaskStatusNotStart, TaskStatusQueued, TaskStatusSubmitted:
		status = dto.VideoStatusQueued
	case TaskStatusInProgress:
		status = dto.VideoStatusInProgress
	case TaskStatusSuccess:
		status = dto.VideoStatusCompleted
	case TaskStatusFailure:
		status = dto.VideoStatusFailed
	default:
		status = dto.VideoStatusUnknown // Default fallback
	}
	return status
}

const (
	TaskStatusNotStart   TaskStatus = "NOT_START"
	TaskStatusSubmitted             = "SUBMITTED"
	TaskStatusQueued                = "QUEUED"
	TaskStatusInProgress            = "IN_PROGRESS"
	TaskStatusFailure               = "FAILURE"
	TaskStatusSuccess               = "SUCCESS"
	TaskStatusUnknown               = "UNKNOWN"
)

// TaskRefundLegacyCutoff separates tasks created before timeout refunds were
// introduced. Those legacy tasks are failed without an automatic refund.
const TaskRefundLegacyCutoff int64 = 1771718400 // 2026-02-22 00:00:00 UTC

type Task struct {
	ID         int64                 `json:"id" gorm:"primary_key;AUTO_INCREMENT"`
	CreatedAt  int64                 `json:"created_at" gorm:"index"`
	UpdatedAt  int64                 `json:"updated_at"`
	TaskID     string                `json:"task_id" gorm:"type:varchar(191);index"` // 第三方id，不一定有/ song id\ Task id
	Platform   constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"` // 平台
	UserId     int                   `json:"user_id" gorm:"index"`
	Group      string                `json:"group" gorm:"type:varchar(50)"` // 修正计费用
	ChannelId  int                   `json:"channel_id" gorm:"index"`
	Quota      int                   `json:"quota"`
	Action     string                `json:"action" gorm:"type:varchar(40);index"` // 任务类型, song, lyrics, description-mode
	Status     TaskStatus            `json:"status" gorm:"type:varchar(20);index"` // 任务状态
	FailReason string                `json:"fail_reason"`
	SubmitTime int64                 `json:"submit_time" gorm:"index"`
	StartTime  int64                 `json:"start_time" gorm:"index"`
	FinishTime int64                 `json:"finish_time" gorm:"index"`
	Progress   string                `json:"progress" gorm:"type:varchar(20);index"`
	Properties Properties            `json:"properties" gorm:"type:json"`
	Username   string                `json:"username,omitempty" gorm:"-"`
	// APIDUO:task-settle-retry:BEGIN
	BillingPendingSubscriptionId int     `json:"-" gorm:"not null;default:0;index:idx_task_pending_sub"`
	CodingRequestId              *string `json:"-" gorm:"type:varchar(128);index;<-:create"`
	BillingPendingTarget         int     `json:"-" gorm:"column:billing_pending_target;type:int;not null;default:0"`
	BillingSettlePending         bool    `json:"-" gorm:"column:billing_settle_pending;not null;default:false"`
	BillingSettleRevision        int64   `json:"-" gorm:"column:billing_settle_revision;not null;default:0"`
	// APIDUO:task-settle-retry:END
	// APIDUO:local-image-async:BEGIN
	// ExecutionMode separates the two ways a task reaches a terminal state:
	//
	//	"" / "upstream"  an advanced-async channel returned a task id; the
	//	                 poller asks the upstream for the state.
	//	"local"          the gateway itself replays the client request against a
	//	                 synchronous channel. The poller must never touch it:
	//	                 there is no upstream task, and GetUpstreamTaskID would
	//	                 fall back to the gateway's own id and query a stranger.
	//
	// Empty is the zero value so rows written before this column existed keep
	// their upstream meaning without a backfill.
	ExecutionMode string `json:"execution_mode,omitempty" gorm:"type:varchar(16);index;default:''"`
	// APIDUO:local-image-async:END
	// 禁止返回给用户，内部可能包含key等隐私信息
	PrivateData TaskPrivateData `json:"-" gorm:"column:private_data;type:json"`
	Data        json.RawMessage `json:"data" gorm:"type:json"`
}

func (t *Task) SetData(data any) {
	b, _ := common.Marshal(data)
	t.Data = json.RawMessage(b)
}

func (t *Task) GetData(v any) error {
	return common.Unmarshal(t.Data, &v)
}

type Properties struct {
	Input             string `json:"input"`
	UpstreamModelName string `json:"upstream_model_name,omitempty"`
	OriginModelName   string `json:"origin_model_name,omitempty"`
}

func (m *Properties) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		*m = Properties{}
		return nil
	}
	return common.Unmarshal(bytesValue, m)
}

func (m Properties) Value() (driver.Value, error) {
	if m == (Properties{}) {
		return nil, nil
	}
	// 必须返回 string 而非 []byte:PG simple protocol 下 []byte 按 bytea 编码,
	// 写 json 列会触发 SQLSTATE 22P02。
	b, err := common.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

/* APIDUO:task-lifecycle:BEGIN */
type TaskPrivateData struct {
	// APIDUO:task-receipt:BEGIN
	SubmissionAttempt string `json:"submission_attempt,omitempty"`
	SubmissionRequest string `json:"submission_request,omitempty"`
	SubmissionTime    int64  `json:"submission_time,omitempty"`
	BillingTokenRef   string `json:"billing_token_ref,omitempty"`
	SubmissionLogged  bool   `json:"submission_logged,omitempty"`
	BillingAttempt    string `json:"billing_attempt,omitempty"`
	// APIDUO:task-receipt:END
	// APIDUO:coding-plan-scope:BEGIN
	CodingSeatId  int `json:"coding_seat_id,omitempty"`
	CodingTokenId int `json:"coding_token_id,omitempty"`
	// APIDUO:coding-plan-scope:END
	Key            string `json:"key,omitempty"`
	UpstreamTaskID string `json:"upstream_task_id,omitempty"` // 上游真实 task ID
	ResultURL      string `json:"result_url,omitempty"`       // 任务成功后的结果 URL（视频地址等）
	// Execution records safe, immutable request provenance. It lives next to
	// other private task state so public task DTOs cannot expose it by accident.
	Execution *TaskExecutionSnapshot `json:"execution,omitempty"`
	// 计费上下文：用于异步退款/差额结算（轮询阶段读取）
	BillingSource    string `json:"billing_source,omitempty"` // "wallet" 或 "subscription"
	BillingChannelId int    `json:"billing_channel_id,omitempty"`
	RefundPending    bool   `json:"refund_pending,omitempty"`
	FundingRefunded  bool   `json:"funding_refunded,omitempty"`
	TokenRefunded    bool   `json:"token_refunded,omitempty"`
	SubscriptionId   int    `json:"subscription_id,omitempty"` // 订阅 ID，用于订阅退款
	TokenId          int    `json:"token_id,omitempty"`        // 令牌 ID，用于令牌额度退款
	// SubscriptionUncovered 是普通订阅在差额结算（提交时或终态）封顶后未覆盖的累计额度。
	// Task.Quota 仍按完整实际用量计；失败退款只能退回订阅实际承担的 task.Quota - 该值。
	SubscriptionUncovered int                 `json:"subscription_uncovered,omitempty"`
	NodeName              string              `json:"node_name,omitempty"`       // 发起任务的节点名，轮询结算阶段据此归属日志而非最后查询节点
	BillingContext        *TaskBillingContext `json:"billing_context,omitempty"` // 计费参数快照（用于轮询阶段重新计算）

	Settlement *TaskSettlementEvidence `json:"settlement,omitempty"`
	// ResponsesBackground records that the openai_responses create request
	// asked for background:true. Every task is durable and survives client
	// disconnect regardless; this only echoes the protocol-level request
	// attribute back on retrieval snapshots.
	ResponsesBackground bool `json:"responses_background,omitempty"`
	// PluginState is plugin-owned cross-round data. Unlike Task.Data it is
	// only replaced when a hook explicitly returns state.
	PluginState json.RawMessage `json:"plugin_state,omitempty"`
	// PollFailures counts consecutive unrecognized or transient poll outcomes.
	PollFailures int `json:"poll_failures,omitempty"`
	// APIDUO:poll-failure-confirm:BEGIN
	// PendingFailure holds a failure one poll reported, waiting for a second
	// poll to confirm it. A vendor's wrapper answers status=failure when its own
	// backend hiccups while the generation is still running, so a single
	// sighting is not evidence that the task ended.
	PendingFailure   string `json:"pending_failure,omitempty"`
	PendingFailureAt int64  `json:"pending_failure_at,omitempty"`
	// APIDUO:poll-failure-confirm:END
	// ResultDiscarded marks an immediate result delivered inline by openai_image
	// or a route with retainResult: false. Retrieval treats the task as missing.
	ResultDiscarded bool `json:"result_discarded,omitempty"`

	// APIDUO:multi-key-task-binding:BEGIN
	// The channel key that submitted this task. Async upstream APIs scope a task
	// to the credential that created it, so a status poll or a retry must use
	// the same key — any other key answers 404, not 401.
	//
	// Both fields are recorded because either alone is wrong. The index is not an
	// identity: inserting or deleting one line renumbers every key after it. The
	// fingerprint alone cannot be found in O(1). Together they give a fast path
	// (the list did not move, the key at that index still hashes the same) and a
	// correct path (scan for the fingerprint).
	MultiKeyIndex       int    `json:"multi_key_index,omitempty"`
	MultiKeyFingerprint string `json:"multi_key_fingerprint,omitempty"`
	// UpstreamKey keeps the credential itself for a short while, so a task stays
	// reachable even after the operator edits the channel's key list — the
	// fingerprint can only find a key that still exists. It carries the same
	// exposure as channels.key (both are plaintext in this database) and is
	// ignored once UpstreamKeyAt is older than taskKeyRetentionSeconds.
	UpstreamKey   string `json:"upstream_key,omitempty"`
	UpstreamKeyAt int64  `json:"upstream_key_at,omitempty"`
	// APIDUO:multi-key-task-binding:END
	// CredentialAccount is the account of the plugin credential that
	// submitted the task, which polls the task and fetches its content.
	CredentialAccount string `json:"credential_account,omitempty"`
	// RequestPlugins is set when a request plugin instance may report the
	// task: the task reports once, at its final state.
	RequestPlugins *TaskRequestPlugins `json:"request_plugins,omitempty"`
}

/* APIDUO:task-lifecycle:END */

// TaskRequestPlugins is what the report of a task needs from its
// submission. The request id and path are in Execution; the model, group,
// user, channel and token are on the task.
type TaskRequestPlugins struct {
	// Instances are the ids of the report instances that matched.
	Instances   []string `json:"instances"`
	Format      string   `json:"format"`
	ChannelType int      `json:"channel_type,omitempty"`
	Attempt     int      `json:"attempt,omitempty"`
	Username    string   `json:"username,omitempty"`
	TokenName   string   `json:"token_name,omitempty"`
	// StartedAt is when the submission started, in Unix milliseconds.
	StartedAt int64 `json:"started_at"`
	// Request is the client body as a report shows it, inline media
	// replaced by references; null when it is not JSON or too large.
	Request json.RawMessage           `json:"request,omitempty"`
	Media   []jsplugin.TransformMedia `json:"media,omitempty"`
	// Record is the submission's public record.
	Record []commonRelay.RequestPluginRecord `json:"record,omitempty"`
}

type TaskExecutionSnapshot struct {
	RequestID   string              `json:"request_id,omitempty"`
	RequestPath string              `json:"request_path,omitempty"`
	TaskPlugin  *TaskPluginSnapshot `json:"task_plugin,omitempty"`
	// APIDUO:local-image-async:BEGIN
	// Request is the client body a locally executed task replays. It exists
	// only for those tasks: a relayed submission's body left with the request,
	// and the upstream never needs it again. It is kept inside PrivateData so
	// no public task DTO can expose it.
	Request json.RawMessage `json:"request,omitempty"`
	// OriginRequest is the client's body as it arrived, before any channel's
	// model mapping. The worker prepares the body per channel from this, because
	// a task that moves to another channel must be re-mapped for it — a frozen
	// vendor name would make every mapping channel unusable as a fallback.
	OriginRequest json.RawMessage `json:"origin_request,omitempty"`
	// TriedChannels records the channels that already failed this task. A
	// rate-limited attempt is worth retrying somewhere else; retrying the same
	// channel is not, and selection needs the list to say "not that one".
	TriedChannels []int `json:"tried_channels,omitempty"`
	// UpstreamURL is where that body must be posted. It is resolved at submit
	// from the channel that accepted the task — the channel's primary endpoint
	// or the URL its adaptor builds — because only the channel knows where its
	// own images live. A worker that instead assumed /v1/images/generations
	// would be right for OpenAI-shaped channels and wrong for every other.
	UpstreamURL string `json:"upstream_url,omitempty"`
	// APIDUO:local-image-async:END
}

// TaskPluginSnapshot contains credential-free identity only. Plugin source,
// request/response payloads, and channel secrets must never be added here.
type TaskPluginSnapshot struct {
	Key        string                    `json:"key"`
	Name       string                    `json:"name"`
	Version    string                    `json:"version"`
	Author     *TaskPluginAuthorSnapshot `json:"author,omitempty"`
	APIVersion int                       `json:"api_version"`
	Generation uint64                    `json:"generation"`
}

type TaskPluginAuthorSnapshot struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

/* APIDUO:task-lifecycle:BEGIN */
// TaskBillingContext 记录任务提交时的计费参数，以便轮询阶段可以重新计算额度。
type TaskBillingContext struct {
	ModelPrice        float64                      `json:"model_price,omitempty"` // 模型单价
	GroupRatio        *float64                     `json:"group_ratio,omitempty"` // nil 表示历史任务未记录该倍率
	PromoFactor       float64                      `json:"promo_factor,omitempty"`
	HasPromo          bool                         `json:"has_promo,omitempty"`
	GroupSpecialRatio float64                      `json:"group_special_ratio,omitempty"`
	HasSpecialRatio   bool                         `json:"has_special_ratio,omitempty"`
	ModelRatio        *float64                     `json:"model_ratio,omitempty"`
	OtherRatios       map[string]float64           `json:"other_ratios,omitempty"`      // 附加倍率（时长、分辨率等）
	OriginModelName   string                       `json:"origin_model_name,omitempty"` // 模型名称，必须为OriginModelName
	PerCallBilling    bool                         `json:"per_call_billing,omitempty"`  // 按次计费：跳过轮询阶段的差额结算
	TieredSnapshot    *billingexpr.BillingSnapshot `json:"tiered_snapshot,omitempty"`
}

/* APIDUO:task-lifecycle:END */

// ResultRetrievable reports whether retrieval surfaces (native query routes,
// protocol retrieve endpoints, artifact projection) may serve this task.
func (t *Task) ResultRetrievable() bool {
	return !t.PrivateData.ResultDiscarded
}

// GetUpstreamTaskID 获取上游真实 task ID（用于与 provider 通信）
// 旧数据没有 UpstreamTaskID 时，TaskID 本身就是上游 ID
func (t *Task) GetUpstreamTaskID() string {
	if t.PrivateData.UpstreamTaskID != "" {
		return t.PrivateData.UpstreamTaskID
	}
	return t.TaskID
}

/* APIDUO:task-lifecycle:BEGIN */
func (t *Task) GetBillingChannelId() int {
	if t.PrivateData.BillingChannelId > 0 {
		return t.PrivateData.BillingChannelId
	}
	if execution := t.PrivateData.Execution; execution != nil {
		for _, id := range execution.TriedChannels {
			if id > 0 {
				return id
			}
		}
	}
	return t.ChannelId
}

/* APIDUO:task-lifecycle:END */

// GetResultURL 获取任务结果 URL（视频地址等）
// 新数据存在 PrivateData.ResultURL 中；旧数据回退到 FailReason（历史兼容）
func (t *Task) GetResultURL() string {
	if t.PrivateData.ResultURL != "" {
		if t.Status == TaskStatusFailure && common.PublicErrorText(t.PrivateData.ResultURL) != t.PrivateData.ResultURL {
			return ""
		}
		return t.PrivateData.ResultURL
	}
	// APIDUO:async-result-url:BEGIN
	// 轮询写 ResultURL 依赖 adaptor 的 result_url_path 命中。上游把地址放在
	// 配置没覆盖的位置时（方舟任务对象是 content.video_url），任务仍是 SUCCESS
	// 但前端拿不到地址，卡片只有一行「已成功」而没有播放器。终态回包就在
	// Data 里，按常见形状兜底读一次。
	if url := apiduoResultURLFromData(t.Data); url != "" {
		return url
	}
	// APIDUO:async-result-url:END
	if t.HasLegacyResultURL() {
		return t.FailReason
	}
	return ""
}

func (t *Task) HasLegacyResultURL() bool {
	if t.Status == TaskStatusFailure {
		return false
	}
	scheme, rest, ok := strings.Cut(strings.TrimSpace(t.FailReason), ":")
	return ok && (strings.EqualFold(scheme, "data") || strings.HasPrefix(rest, "//") &&
		(strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "http")))
}

// Older successful tasks use FailReason for their result URL.
func (t *Task) PublicFailReason() string {
	if t.Status == TaskStatusSuccess && t.HasLegacyResultURL() {
		return t.FailReason
	}
	return common.PublicErrorText(t.FailReason)
}

func (t *Task) PublicData() json.RawMessage {
	if t.Status == TaskStatusFailure && len(t.Data) > 0 {
		return json.RawMessage(common.PublicErrorFieldsJSON(string(t.Data)))
	}
	return t.Data
}

// GenerateTaskID 生成对外暴露的 task_xxxx 格式 ID
func GenerateTaskID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "task_" + key
}

func (p *TaskPrivateData) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		return nil
	}
	return common.Unmarshal(bytesValue, p)
}

/* APIDUO:task-lifecycle:BEGIN */
func (p TaskPrivateData) Value() (driver.Value, error) {
	if p.ResultDiscarded {
		// A plugin can return the inline image itself as the result URL.
		// The submit presenter and report still have the in-memory result.
		p.ResultURL = ""
	}
	// APIDUO:task-receipt:BEGIN
	if p.BillingTokenRef == "" && p.SubmissionAttempt == "" && p.BillingAttempt == "" && p.SubmissionRequest == "" && p.SubmissionTime == 0 && !p.SubmissionLogged &&
		p.Key == "" && p.UpstreamTaskID == "" && p.ResultURL == "" &&
		// APIDUO:task-receipt:END
		p.Execution == nil && p.BillingSource == "" && p.SubscriptionId == 0 && p.SubscriptionUncovered == 0 &&
		p.BillingChannelId == 0 && !p.RefundPending && !p.FundingRefunded && !p.TokenRefunded &&
		p.MultiKeyFingerprint == "" && p.UpstreamKey == "" && p.CredentialAccount == "" &&
		p.CodingSeatId == 0 && p.CodingTokenId == 0 && p.TokenId == 0 && p.NodeName == "" && p.BillingContext == nil && p.Settlement == nil &&
		!p.ResponsesBackground && len(p.PluginState) == 0 && p.PollFailures == 0 &&
		!p.ResultDiscarded && p.RequestPlugins == nil {
		return nil, nil
	}
	// 同 Properties.Value:string 避免 PG simple protocol 的 bytea 编码。
	b, err := common.Marshal(p)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

/* APIDUO:task-lifecycle:END */

// SyncTaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type SyncTaskQueryParams struct {
	Platform       constant.TaskPlatform
	ChannelID      string
	TaskID         string
	UserID         string
	Action         string
	Status         string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
	// APIDUO:task-filters:BEGIN
	Model    string
	Statuses []string
	// 任务表不存 username（Task.Username 是 gorm:"-"），按用户名筛走 users
	// 子查询换成 user_id 集合，见 applyApiduoTaskUsernameFilter。
	Username string
	// 「用户」关键词：复用用户管理页的搜索语义（username / email / display_name /
	// 数字 id），由 applyApiduoTaskUserKeywordFilter 解析成 user_id 集合。
	UserKeyword string
	// APIDUO:task-filters:END
}

/* APIDUO:task-lifecycle:BEGIN */
func InitTask(platform constant.TaskPlatform, relayInfo *commonRelay.RelayInfo) *Task {
	properties := Properties{}
	privateData := TaskPrivateData{}
	if relayInfo != nil && relayInfo.ChannelMeta != nil {
		privateData.BillingChannelId = relayInfo.ChannelId
		// A New API channel may rotate between several gateway tokens, so the
		// task keeps the key that submitted it and polls with the same identity.
		if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeGemini ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeVertexAi ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeNewAPI {
			privateData.Key = relayInfo.ChannelMeta.ApiKey
		}
		if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeTaskPlugin {
			if credential, ok := jsplugin.ParseCredential(relayInfo.ChannelMeta.ApiKey); ok {
				privateData.CredentialAccount = credential.AccountID
			}
		}
		if relayInfo.UpstreamModelName != "" {
			properties.UpstreamModelName = relayInfo.UpstreamModelName
		}
		if relayInfo.OriginModelName != "" {
			properties.OriginModelName = relayInfo.OriginModelName
		}
	}

	// 使用预生成的公开 ID（如果有），否则新生成
	taskID := ""
	if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.PublicTaskID != "" {
		taskID = relayInfo.TaskRelayInfo.PublicTaskID
	} else {
		taskID = GenerateTaskID()
	}

	t := &Task{
		TaskID:      taskID,
		UserId:      relayInfo.UserId,
		Group:       relayInfo.UsingGroup,
		SubmitTime:  time.Now().Unix(),
		Status:      TaskStatusNotStart,
		Progress:    "0%",
		ChannelId:   relayInfo.ChannelId,
		Platform:    platform,
		Properties:  properties,
		PrivateData: privateData,
	}
	return t
}

/* APIDUO:task-lifecycle:END */

func TaskGetAllUserTask(userId int, startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB.Where("user_id = ?", userId)

	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		// 假设您已将前端传来的时间戳转换为数据库所需的时间格式，并处理了时间戳的验证和解析
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	// APIDUO:task-filters:BEGIN
	query = applyApiduoTaskFilters(query, queryParams)
	// APIDUO:task-filters:END

	// 获取数据
	// Task lists never render the persisted upstream snapshot; the dashboard
	// loads media through the artifacts endpoint instead.
	err = query.Omit("channel_id", "data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

func TaskGetAllTasks(startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB

	// 添加过滤条件
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	// APIDUO:task-filters:BEGIN
	query = applyApiduoTaskFilters(query, queryParams)
	// APIDUO:task-filters:END

	// 获取数据
	err = query.Omit("data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

// unfinishedTasks keeps tasks whose status is neither FAILURE nor SUCCESS.
// It writes the condition as the ranges around the two terminal statuses
// (FAILURE sorts before SUCCESS), so the database reads only unfinished rows
// from the status index instead of scanning every finished task.
func unfinishedTasks(tx *gorm.DB) *gorm.DB {
	return tx.Where("status < ? OR (status > ? AND status < ?) OR status > ?",
		TaskStatusFailure, TaskStatusFailure, TaskStatusSuccess, TaskStatusSuccess)
}

func GetTimedOutUnfinishedTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	// APIDUO:local-image-async:BEGIN
	// A local task has no upstream id to poll, and the timeout sweep must not
	// kill it on the upstream deadline. Upstream progress can reach 100% before
	// the task enters a terminal state, so the sweep keys on status only.
	err := DB.Scopes(unfinishedTasks).
		Where("execution_mode <> ?", TaskExecutionModeLocal).
		Where("submit_time < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	// APIDUO:local-image-async:END
	if err != nil {
		return nil
	}
	return tasks
}

func GetAllUnFinishSyncTasks(limit int) []*Task {
	var tasks []*Task
	var err error
	// Upstream progress can reach 100% before the task enters a terminal state.
	// APIDUO:local-image-async:BEGIN
	// A local task has no upstream id; the poller would query the vendor with
	// the gateway's own task id every tick and give up after TaskPollMaxFailures.
	err = DB.Scopes(unfinishedTasks).
		Where("execution_mode <> ?", TaskExecutionModeLocal).
		Limit(limit).Order("id").Find(&tasks).Error
	// APIDUO:local-image-async:END
	if err != nil {
		return nil
	}
	return tasks
}

/* APIDUO:task-lifecycle:BEGIN */
func pendingTaskRefunds(db *gorm.DB) *gorm.DB {
	db = db.Where("status = ? AND quota > 0", TaskStatusFailure)
	if db.Dialector.Name() == "postgres" {
		return db.Where("private_data->>'refund_pending' = 'true'")
	}
	return db.Where("json_extract(private_data, '$.refund_pending') = true")
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func GetPendingTaskRefunds(ctx context.Context, afterID int64, limit int) ([]*Task, error) {
	var tasks []*Task
	err := pendingTaskRefunds(DB.WithContext(ctx)).Where("id > ?", afterID).
		Order("id").Limit(limit).Find(&tasks).Error
	return tasks, err
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// HasUnfinishedSyncTasks also wakes the scheduler for outstanding terminal refunds.
func HasUnfinishedSyncTasks() bool {
	var id int64
	// APIDUO:local-image-async:BEGIN
	// Local tasks are deliberately *included* here even though the upstream
	// poller skips them: this check decides whether the scheduler runs at all,
	// and the same pass is what executes local tasks. Excluding them would
	// leave every local task with no scheduler to pick it up — the worker would
	// only run while some unrelated upstream task happened to be pending.
	err := DB.Model(&Task{}).
		Scopes(unfinishedTasks).
		Or(pendingTaskRefunds(DB)).
		Limit(1).
		Pluck("id", &id).Error
	// APIDUO:local-image-async:END
	return err == nil && id != 0
}

/* APIDUO:task-lifecycle:END */

func GetByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("task_id = ?", taskId).First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

// GetUniqueByOnlyTaskId resolves a public task identifier only when exactly one
// row owns it. Historical task identifiers were not globally unique, so
// capability-based reads must fail closed instead of selecting an arbitrary
// tenant's row.
func GetUniqueByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var tasks []*Task
	if err := DB.Where("task_id = ?", taskId).Order("id").Limit(2).Find(&tasks).Error; err != nil {
		return nil, false, err
	}
	if len(tasks) != 1 {
		return nil, false, nil
	}
	return tasks[0], true, nil
}

func GetByTaskId(userId int, taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("user_id = ? and task_id = ?", userId, taskId).
		First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func GetByTaskIdsForPlatforms(userID int, platforms []constant.TaskPlatform, taskIDs []string) ([]*Task, error) {
	if len(platforms) == 0 || len(taskIDs) == 0 {
		return nil, nil
	}
	var tasks []*Task
	err := DB.
		Where("user_id = ? AND platform IN ? AND task_id IN ?", userID, platforms, taskIDs).
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTaskForProtocolObservation reloads one public task through the ownership
// boundary used by long-lived plugin protocol observers. A missing task,
// foreign user, and wrong plugin platform are deliberately indistinguishable.
func GetTaskForProtocolObservation(ctx context.Context, userID int, platform constant.TaskPlatform, taskID string) (*Task, bool, error) {
	if taskID == "" {
		return nil, false, nil
	}
	var task Task
	err := DB.WithContext(ctx).
		Where("user_id = ? AND platform = ? AND task_id = ?", userID, platform, taskID).
		First(&task).Error
	exists, err := RecordExist(err)
	if err != nil || !exists {
		return nil, exists, err
	}
	return &task, true, nil
}

func (Task *Task) Insert() error {
	return Task.InsertWithContext(context.Background())
}

// InsertWithContext creates the row. omitColumns are left out of the INSERT
// (for example "data" when the submit route discards the upstream snapshot)
// while the in-memory task keeps its values for presentation.
func (Task *Task) InsertWithContext(ctx context.Context, omitColumns ...string) error {
	tx := DB.WithContext(ctx)
	// APIDUO:task-settle-retry:BEGIN
	return Task.insertSubmission(tx, omitColumns...)
	// APIDUO:task-settle-retry:END
}

type taskSnapshot struct {
	Status       TaskStatus
	Progress     string
	StartTime    int64
	FinishTime   int64
	FailReason   string
	ResultURL    string
	Data         json.RawMessage
	PluginState  json.RawMessage
	PollFailures int
}

func (s taskSnapshot) Equal(other taskSnapshot) bool {
	return s.Status == other.Status &&
		s.Progress == other.Progress &&
		s.StartTime == other.StartTime &&
		s.FinishTime == other.FinishTime &&
		s.FailReason == other.FailReason &&
		s.ResultURL == other.ResultURL &&
		bytes.Equal(s.Data, other.Data) &&
		bytes.Equal(s.PluginState, other.PluginState) &&
		s.PollFailures == other.PollFailures
}

func (t *Task) Snapshot() taskSnapshot {
	return taskSnapshot{
		Status:       t.Status,
		Progress:     t.Progress,
		StartTime:    t.StartTime,
		FinishTime:   t.FinishTime,
		FailReason:   t.FailReason,
		ResultURL:    t.PrivateData.ResultURL,
		Data:         t.Data,
		PluginState:  t.PrivateData.PluginState,
		PollFailures: t.PrivateData.PollFailures,
	}
}

func (Task *Task) Update() error {
	var err error
	err = DB.Save(Task).Error
	return err
}

func (t *Task) UpdateQuota() error {
	return DB.Model(t).Update("quota", t.Quota).Error
}

/* APIDUO:task-lifecycle:BEGIN */
func (t *Task) RefundFunding(ctx context.Context) error {
	var walletUserID int
	/* APIDUO:coding-plan-task-refund:BEGIN */
	var codingRefund codingPlanTaskRefund
	/* APIDUO:coding-plan-task-refund:END */
	// APIDUO:task-log-commit:BEGIN
	err := t.updateRefund(ctx, 0, func(tx *gorm.DB, task *Task) error {
		// APIDUO:task-log-commit:END
		if task.PrivateData.FundingRefunded {
			return nil
		}
		if task.PrivateData.BillingSource == "subscription" && task.PrivateData.SubscriptionId > 0 {
			var sub UserSubscription
			if err := lockForUpdate(tx).First(&sub, task.PrivateData.SubscriptionId).Error; err != nil {
				return err
			}
			if sub.UserId != task.UserId {
				return errors.New("task subscription owner mismatch")
			}
			if !sub.CodingEnabled {
				// 普通订阅结算封顶后 task.Quota 含未覆盖部分，退款只退订阅实际承担的额度；
				// Token、用户、渠道统计仍在 CompleteRefund 按完整 task.Quota 回退。
				refundable := int64(task.Quota) - int64(task.PrivateData.SubscriptionUncovered)
				if refundable < 0 {
					refundable = 0
				}
				sub.AmountUsed = max(0, sub.AmountUsed-refundable)
				if err := tx.Model(&sub).Select("amount_used", "updated_at").Updates(&sub).Error; err != nil {
					return err
				}
			}
			/* APIDUO:coding-plan-task-refund:BEGIN */
			// Coding 订阅的失败退款同步 reservation 的 settled_quota，窗口占用在事务提交后释放。
			if err := captureCodingPlanTaskRefund(tx, task, &sub, &codingRefund); err != nil {
				return err
			}
			/* APIDUO:coding-plan-task-refund:END */
		} else {
			if err := common.ValidateWalletQuota(task.Quota); err != nil {
				return err
			}
			result := tx.Unscoped().Model(&User{}).Where("id = ? AND quota <= ?", task.UserId, common.MaxWalletQuota-task.Quota).
				Update("quota", gorm.Expr("quota + ?", task.Quota))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("wallet missing or refund exceeds quota limit")
			}
			walletUserID = task.UserId
		}
		task.PrivateData.FundingRefunded = true
		return nil
	})
	if err == nil {
		/* APIDUO:coding-plan-task-refund:BEGIN */
		releaseCodingPlanTaskRefundWindows(&codingRefund)
		/* APIDUO:coding-plan-task-refund:END */
	}
	// APIDUO:task-receipt:BEGIN
	if walletUserID > 0 {
		refreshWallet(walletUserID)
		// APIDUO:wallet-sync:BEGIN
		// 钱包退款可能把余额抬回提醒阈值；恢复标记，下次跌破时仍会提醒。
		rearmWalletQuotaReminderIfRecovered(walletUserID)
		// APIDUO:wallet-sync:END
	}
	// APIDUO:task-receipt:END
	return err
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// CompleteRefund returns the amount this caller cleared, for the refund log.
func (t *Task) CompleteRefund(ctx context.Context) (int, error) {
	return t.CompleteRefundWithReason(ctx, "")
}

func (t *Task) CompleteRefundWithReason(ctx context.Context, reason string) (int, error) {
	var refunded int
	var token Token
	// APIDUO:task-log-barrier:BEGIN
	producer := registerLogProducer(Log{RequestId: t.TaskID, UserId: t.UserId}, false, true)
	if producer.expired.Load() {
		return 0, ErrTaskBillingClosed
	}
	at, release := producer.row.CreatedAt, producer.finish
	defer release()
	// APIDUO:task-log-barrier:END
	// APIDUO:token-task-lock:BEGIN
	tokenID, unlock, err := lockTaskToken(ctx, t.ID)
	if err != nil {
		return 0, err
	}
	defer unlock()
	err = t.updateRefund(ctx, at, func(tx *gorm.DB, task *Task) error {
		if task.PrivateData.TokenId != tokenID {
			return errors.New("task token changed during refund")
		}
		// APIDUO:token-task-lock:END
		if !task.PrivateData.FundingRefunded {
			return errors.New("task funding refund is pending")
		}
		// APIDUO:task-preflight:BEGIN
		if err := producer.startAdjustment(-task.Quota); err != nil {
			return err
		}
		// APIDUO:task-preflight:END
		if id := task.PrivateData.TokenId; id > 0 && !task.PrivateData.TokenRefunded {
			if err := lockForUpdate(tx.Unscoped()).Select("id", "key", "name").Where("user_id = ?", task.UserId).First(&token, id).Error; err != nil {
				return err
			}
			if token.Key == "" || task.PrivateData.BillingTokenRef != "" && task.PrivateData.BillingTokenRef != AccessTokenFingerprint(token.Key) {
				return errors.New("task token identity mismatch")
			}
			if err := tx.Unscoped().Model(&token).Where("user_id = ?", task.UserId).Updates(map[string]any{
				"remain_quota":  gorm.Expr("remain_quota + ?", task.Quota),
				"used_quota":    gorm.Expr("used_quota - ?", task.Quota),
				"accessed_time": common.GetTimestamp(),
			}).Error; err != nil {
				return err
			}
		}
		usage := gorm.Expr("used_quota - ?", task.Quota)
		if err := tx.Unscoped().Model(&User{}).Where("id = ?", task.UserId).Update("used_quota", usage).Error; err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", task.GetBillingChannelId()).Update("used_quota", usage).Error; err != nil {
			return err
		}
		// APIDUO:task-log-barrier:BEGIN
		if err := enqueueTaskRefund(tx, task, token.Name, reason, at); err != nil {
			// APIDUO:task-log-barrier:END
			return err
		}
		task.PrivateData.TokenRefunded = true
		task.PrivateData.RefundPending = false
		refunded, task.Quota = task.Quota, 0
		return nil
	})
	// APIDUO:token-task-lock:BEGIN
	release()
	if err != nil {
		if token.Id > 0 {
			distrustTokenQuota(token.Id)
		}
		return 0, err
	}
	if token.Id > 0 {
		syncTokenQuotaLocked(token.Id, token.Key, refunded)
	}
	// APIDUO:token-task-lock:END
	return refunded, nil
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus or changed its revision.
//
// Uses Model().Select("*").Updates() instead of Save() because GORM's Save
// falls back to INSERT ON CONFLICT when the WHERE-guarded UPDATE matches
// zero rows, which silently bypasses the CAS guard.
func (t *Task) UpdateWithStatus(fromStatus TaskStatus) (bool, error) {
	revision := t.BillingSettleRevision
	// Same-status polls also rewrite private_data, including the billing snapshot.
	t.BillingSettleRevision++
	previous := t.BillingPendingSubscriptionId
	t.BillingPendingSubscriptionId = t.pendingSubscription(t.BillingPendingTarget)
	var result *gorm.DB
	update := func(tx *gorm.DB) error {
		// A concurrent poll can fill submit_time without changing status. Its date governs refunds.
		result = tx.Model(t).Where("status = ? AND billing_settle_revision = ?", fromStatus, revision).
			Where("COALESCE(submit_time, 0) IN (0, ?)", t.SubmitTime).
			Select("*").Updates(t)
		if result.Error != nil || result.RowsAffected == 0 || t.BillingPendingSubscriptionId == 0 {
			return result.Error
		}
		return lockPendingSubscription(tx, t.BillingPendingSubscriptionId)
	}
	var err error
	if t.BillingPendingSubscriptionId > 0 {
		err = DB.Transaction(update)
	} else {
		err = update(DB)
	}
	if err != nil || result.RowsAffected == 0 {
		t.BillingSettleRevision, t.BillingPendingSubscriptionId = revision, previous
	}
	if err != nil {
		return false, err
	}
	return result.RowsAffected > 0, nil
}

/* APIDUO:task-lifecycle:END */

// TaskBulkUpdateByID performs an unconditional bulk UPDATE by primary key IDs.
// WARNING: This function has NO CAS (Compare-And-Swap) guard — it will overwrite
// any concurrent status changes. DO NOT use in billing/quota lifecycle flows
// (e.g., timeout, success, failure transitions that trigger refunds or settlements).
// For status transitions that involve billing, use Task.UpdateWithStatus() instead.
func TaskBulkUpdateByID(ids []int64, params map[string]any) error {
	if len(ids) == 0 {
		return nil
	}
	return DB.Model(&Task{}).
		Where("id in (?)", ids).
		Updates(params).Error
}

type TaskQuotaUsage struct {
	Mode  string  `json:"mode"`
	Count float64 `json:"count"`
}

// TaskCountAllTasks returns total tasks that match the given query params (admin usage)
func TaskCountAllTasks(queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{})
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	// APIDUO:task-filters:BEGIN
	query = applyApiduoTaskFilters(query, queryParams)
	// APIDUO:task-filters:END
	_ = query.Count(&total).Error
	return total
}

// TaskCountAllUserTask returns total tasks for given user
func TaskCountAllUserTask(userId int, queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{}).Where("user_id = ?", userId)
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	// APIDUO:task-filters:BEGIN
	query = applyApiduoTaskFilters(query, queryParams)
	// APIDUO:task-filters:END
	_ = query.Count(&total).Error
	return total
}
func (t *Task) ToOpenAIVideo() *dto.OpenAIVideo {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = t.TaskID
	openAIVideo.Status = t.Status.ToVideoStatus()
	openAIVideo.Model = t.Properties.OriginModelName
	openAIVideo.SetProgressStr(t.Progress)
	openAIVideo.CreatedAt = t.CreatedAt
	if t.Status == TaskStatusSuccess {
		if t.FinishTime != 0 {
			openAIVideo.CompletedAt = t.FinishTime
		} else {
			openAIVideo.CompletedAt = t.UpdatedAt
		}
	}
	return openAIVideo
}

// APIDUO:local-image-async:BEGIN

// Task execution modes. See Task.ExecutionMode.
const (
	TaskExecutionModeUpstream = "upstream"
	TaskExecutionModeLocal    = "local"
)

// ClaimLocalImageAsyncTasks returns local tasks that no worker has started yet.
//
// The caller must still claim each row with UpdateWithStatus before executing
// it: this query only narrows the candidate set, it does not reserve anything.
func ClaimLocalImageAsyncTasks(limit int) []*Task {
	if limit <= 0 {
		return nil
	}
	var tasks []*Task
	err := DB.Where("execution_mode = ?", TaskExecutionModeLocal).
		Where("status IN ?", []TaskStatus{TaskStatusNotStart, TaskStatusQueued}).
		Order("id").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// ClaimStaleLocalImageAsyncTasks returns local tasks a dead worker left running.
//
// It is a claim, not a write: the caller still fails each row through the same
// compare-and-swap the worker uses, so a task that finished in the meantime is
// left alone.
func ClaimStaleLocalImageAsyncTasks(cutoffUnix int64, limit int) []*Task {
	if limit <= 0 {
		return nil
	}
	var tasks []*Task
	err := DB.Where("execution_mode = ?", TaskExecutionModeLocal).
		Where("status = ?", TaskStatusInProgress).
		Where("start_time > 0 AND start_time < ?", cutoffUnix).
		Order("id").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// CountLocalImageAsyncQueue reports pending local tasks, in total and for one
// user.
//
// One query for both numbers: admission is on the submission path, and two
// round trips per image request is a cost paid on every healthy request to
// answer a question that only matters when the queue is long.
//
// COALESCE because SUM over no rows is NULL, and a NULL into an int64 fails the
// scan — an empty queue would read as an error.
func CountLocalImageAsyncQueue(userID int) (total int64, mine int64, err error) {
	var row struct {
		Total int64
		Mine  int64
	}
	err = DB.Model(&Task{}).
		Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN user_id = ? THEN 1 ELSE 0 END), 0) AS mine", userID).
		Where("execution_mode = ?", TaskExecutionModeLocal).
		Where("status IN ?", []TaskStatus{TaskStatusNotStart, TaskStatusQueued}).
		Scan(&row).Error
	return row.Total, row.Mine, err
}

// DatabaseNow returns the current time from the database's own clock.
//
// Claiming a task records when its worker started; the reaper decides a worker
// is gone by comparing that record with "now". If the two sides read different
// clocks — an application clock on one node, the database on another — a few
// seconds of skew become a false verdict: a live task reaped mid-flight, or a
// dead one that never gets reaped. Reading both from the same source removes
// the comparison entirely.
//
// The fallback keeps a broken clock readable: an error here would make the
// caller treat a live task as ancient.
func DatabaseNow() int64 {
	var now int64
	var err error
	switch DB.Dialector.Name() {
	case "sqlite":
		err = DB.Raw("SELECT CAST(strftime('%s','now') AS INTEGER)").Scan(&now).Error
	case "postgres":
		err = DB.Raw("SELECT EXTRACT(EPOCH FROM now())::bigint").Scan(&now).Error
	default:
		err = DB.Raw("SELECT UNIX_TIMESTAMP()").Scan(&now).Error
	}
	if err != nil || now <= 0 {
		return time.Now().Unix()
	}
	return now
}

// APIDUO:local-image-async:END
