package dto

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// AdvancedAsyncConfig describes a generic submit-then-poll upstream for an
// Advanced Custom channel (type 58). The channel keeps its synchronous routes
// in advanced_custom; this block describes the vendor's task API: where to
// submit, where to poll, and how to read the task id, status and result out of
// each reply.
//
// It is intentionally data-only. Adding an upstream means editing this JSON,
// not writing an adaptor.
type AdvancedAsyncConfig struct {
	// Protocol selects the built-in client shape this channel speaks:
	//
	//	"images"  submit answers a task id, GET <incoming>/{id} answers a
	//	          standard Images response once the task is terminal;
	//	"ark"     the Volcengine Ark task shape, the client polls the task
	//	          object itself;
	//	"custom"  no built-in shape, the fields below describe everything.
	//
	// 它只固定**形状**与默认值，不固定地址：上下游端点仍然逐条可改，
	// 因为同一套形状在不同供应商那里的路径并不一致。默认 custom。
	Protocol string `json:"protocol,omitempty"`
	// IncomingPaths are the client paths this channel serves through its task
	// API. The distributor matches them before the synchronous route table, so
	// an async channel does not need a dummy sync route for the same path.
	IncomingPaths []string `json:"incoming_paths,omitempty"`
	// APIDUO:builtin-upstream:BEGIN
	// Upstream names a built-in driver that owns the submit/query wire format.
	//
	// 空值表示"自定义"：地址、方法、字段路径全部由下面的 Submit/Query/Fields
	// 描述。非空时那些字段由驱动提供，渠道里只留驱动自己的参数——一个上游的
	// 地址、动作名、签名算法与状态词表是它的事实，不是运营的选择；让每个渠道
	// 各填一遍，等于允许每个渠道各填错一遍。
	Upstream string `json:"upstream,omitempty"`
	// UpstreamConfig is the driver's own configuration, stored verbatim.
	//
	// 用 RawMessage 而不是具体结构体：relaykit/dto 是独立模块，不能 import
	// relay 层的驱动包。驱动的校验在保存期由它自己完成，这里只保证能存取。
	UpstreamConfig json.RawMessage `json:"upstream_config,omitempty"`
	// APIDUO:builtin-upstream:END
	Submit AdvancedAsyncSubmit `json:"submit"`
	Query  AdvancedAsyncQuery  `json:"query"`
	Fields AdvancedAsyncFields `json:"fields"`
	// SyncBridge makes the synchronous Images entry wait for the task this
	// channel just created. It is the opposite direction of the async entry:
	// the client asks once and gets the image, instead of polling.
	SyncBridge *AdvancedAsyncSyncBridge `json:"sync_bridge,omitempty"`
	Billing    AdvancedAsyncBilling     `json:"billing,omitempty"`
}

// AdvancedAsyncSyncBridge answers the synchronous Images entry from the task
// API instead of returning 202 with an id.
//
// It exists because some clients only speak the synchronous contract and
// cannot poll: their SDK calls POST /v1/images/generations and expects
// {data:[{url}]}. The gateway still creates a task — billing, settlement and
// the async entry keep working unchanged — but it waits for that task inside
// the request and renders the finished result.
//
// The switch is per channel because upstream latency differs by an order of
// magnitude between providers, and because a channel whose model also has a
// synchronous source must not quietly become the fast path.
type AdvancedAsyncSyncBridge struct {
	// Enabled turns the bridge on for this channel. A channel that does not
	// enable it keeps failing the synchronous entry with "no available
	// channel", which is today's behaviour.
	Enabled bool `json:"enabled,omitempty"`
	// MaxWaitSeconds bounds the wait. It is required — no default — because
	// the right value comes from the edge's read timeout, not from a guess
	// the operator accepts by not reading the field.
	MaxWaitSeconds int `json:"max_wait_seconds,omitempty"`
	// PollIntervalMS is the delay between two upstream queries. Empty keeps
	// the default so an older configuration does not poll in a tight loop.
	PollIntervalMS int `json:"poll_interval_ms,omitempty"`
}

// AdvancedAsyncSubmit is the vendor endpoint that creates a task.
type AdvancedAsyncSubmit struct {
	// UpstreamPath is a path starting with / (joined with the channel base
	// URL) or a full http(s) URL. It may contain {model}, replaced with the
	// upstream model name.
	UpstreamPath string `json:"upstream_path"`
	// Method defaults to POST.
	Method string `json:"method,omitempty"`
	// Auth defaults to the channel's Bearer api key.
	Auth *AdvancedCustomRouteAuth `json:"auth,omitempty"`
	// ContentType is "json" (default) or "multipart". Multipart forwards the
	// client request body as multipart/form-data.
	ContentType string `json:"content_type,omitempty"`
}

// AdvancedAsyncQuery is the vendor endpoint that reports task state.
type AdvancedAsyncQuery struct {
	// UpstreamPath is a path starting with / or a full http(s) URL. A
	// {task_id} placeholder is replaced in place; otherwise the id is sent as
	// TaskIDParam in the location named by TaskIDLocation.
	UpstreamPath string `json:"upstream_path"`
	// Method defaults to GET.
	Method string `json:"method,omitempty"`
	// TaskIDParam defaults to task_id.
	TaskIDParam string `json:"task_id_param,omitempty"`
	// TaskIDLocation is "query" (default) or "path".
	TaskIDLocation string `json:"task_id_location,omitempty"`
	// Auth defaults to the channel's Bearer api key.
	Auth *AdvancedCustomRouteAuth `json:"auth,omitempty"`
}

// AdvancedAsyncFields tells the gateway where to find values in vendor JSON.
// Each entry is a path of object keys and array indexes, for example
// ["data", "task", "id"] or ["output", "0", "url"].
type AdvancedAsyncFields struct {
	// TaskIDPath is the single path to the task id in the submit reply.
	// TaskIDPaths supersedes it when non-empty.
	TaskIDPath []string `json:"task_id_path"`
	// TaskIDPaths are ordered alternatives for the task id in the submit
	// reply: the first path that yields a non-empty value wins, so priority is
	// list order and nothing is hardcoded.
	//
	// Vendors spell the same field differently — Volcengine Ark answers
	// {"id": ...}, the async Images wrappers answer {"task_id": ...} — and a
	// channel must be able to accept both without the operator having to know
	// which one this reply used. The list wins when both forms are present;
	// TaskIDPath stays supported so configurations saved before it existed
	// keep working.
	TaskIDPaths   [][]string `json:"task_id_paths,omitempty"`
	StatusPath    []string   `json:"status_path"`
	ResultURLPath []string   `json:"result_url_path,omitempty"`
	ProgressPath  []string   `json:"progress_path,omitempty"`
	ErrorPath     []string   `json:"error_path,omitempty"`
	// CompletionTokensPath and TotalTokensPath locate the vendor's token counts
	// in the query reply. They feed the "tokens" usage fact a billing
	// expression reads; leaving both empty keeps tokens at zero, so a
	// token-priced model settles on its no-token tier.
	CompletionTokensPath []string `json:"completion_tokens_path,omitempty"`
	TotalTokensPath      []string `json:"total_tokens_path,omitempty"`
	// StatusMap maps a vendor status (as written in the reply) to one of
	// NOT_START / SUBMITTED / QUEUED / IN_PROGRESS / SUCCESS / FAILURE /
	// UNKNOWN. When empty, common vendor words are recognized.
	StatusMap map[string]string `json:"status_map,omitempty"`
}

// TaskIDCandidates returns the task-id paths to try, in priority order.
//
// An empty path is dropped rather than returned: LookupAdvancedAsyncPath
// treats an empty path as the root, so keeping one would read the whole reply
// body as the task id on a vendor that omits the field entirely.
func (f AdvancedAsyncFields) TaskIDCandidates() [][]string {
	candidates := make([][]string, 0, len(f.TaskIDPaths)+1)
	for _, path := range f.TaskIDPaths {
		if len(path) > 0 {
			candidates = append(candidates, path)
		}
	}
	if len(candidates) == 0 && len(f.TaskIDPath) > 0 {
		candidates = append(candidates, f.TaskIDPath)
	}
	return candidates
}

// AdvancedAsyncBilling carries the request facts a task price reads. The price
// and the way the facts combine live in the model's billing expression: a
// channel that declared billing modes here could only reinterpret the same
// ModelPrice as a call price or a second price, which made one model's price
// mean different things depending on which channel served it.
type AdvancedAsyncBilling struct {
	// DurationPath locates the requested seconds in the client request body.
	// Defaults to ["duration"], which is where the Ark task shape writes it.
	DurationPath []string `json:"duration_path,omitempty"`
	// DefaultSeconds applies when the request carries no readable duration. It
	// only feeds the "seconds" usage fact; an expression that never reads that
	// fact is unaffected.
	DefaultSeconds float64 `json:"default_seconds,omitempty"`
	// TokenFallbackPrice is charged when a finished task reports no token
	// counts, so a token-priced expression never settles at its zero-token
	// tier by accident. Zero leaves the reservation untouched.
	TokenFallbackPrice float64 `json:"token_fallback_price,omitempty"`
	// APIDUO:billing-factors:BEGIN
	// Factors multiply the price by values carried in the client request, which
	// covers dimensions an expression cannot read from the vendor reply — a
	// vendor charging 720P and 1080P at different rates. See
	// AdvancedAsyncBillingFactor.
	Factors []AdvancedAsyncBillingFactor `json:"factors,omitempty"`
	// APIDUO:billing-factors:END
}

const (
	AdvancedAsyncContentTypeJSON      = "json"
	AdvancedAsyncContentTypeMultipart = "multipart"

	AdvancedAsyncTaskIDQuery = "query"
	AdvancedAsyncTaskIDPath  = "path"

	AdvancedAsyncProtocolImages = "images"
	AdvancedAsyncProtocolArk    = "ark"
	AdvancedAsyncProtocolCustom = "custom"

	// Sync-bridge limits. The wait cap is a resource bound, not a product
	// decision: every waiting request holds a goroutine and one client
	// connection, and an operator who needs longer should question the
	// upstream instead of the number.
	AdvancedAsyncSyncBridgeMaxWaitSeconds        = 300
	AdvancedAsyncSyncBridgeMinPollIntervalMS     = 500
	AdvancedAsyncSyncBridgeMaxPollIntervalMS     = 10000
	AdvancedAsyncSyncBridgeDefaultPollIntervalMS = 2000

	// AdvancedAsyncSyncImagesPath is the synchronous OpenAI Images endpoint.
	// Advanced-async channels (type 8001) never serve synchronous traffic, so
	// no protocol may claim it as an inbound entry: a channel that did would be
	// picked by the distributor's path filter for plain synchronous requests
	// and then fail, because the type has no synchronous adaptor.
	AdvancedAsyncSyncImagesPath = "/v1/images/generations"

	// AdvancedAsyncSyncImagesEditsPath is the synchronous Images edit endpoint,
	// reserved for the same reason.
	AdvancedAsyncSyncImagesEditsPath = "/v1/images/edits"

	advancedAsyncDefaultTaskIDParam = "task_id"
)

// IsAdvancedAsyncReservedSyncPath reports whether the path belongs to the
// synchronous relay.
//
// Type 8001 is async-only: it has no synchronous adaptor, so it must never
// answer such a path. The distributor's path filter would otherwise pick an
// async channel for a plain synchronous request as soon as one of them listed
// the path as its inbound entry.
func IsAdvancedAsyncReservedSyncPath(requestPath string) bool {
	switch strings.TrimSpace(requestPath) {
	case AdvancedAsyncSyncImagesPath, AdvancedAsyncSyncImagesEditsPath:
		return true
	default:
		return false
	}
}

// SupportsIncomingPath reports whether the client path is served by the task
// API. The distributor matches it before the synchronous route table.
//
// 路径可以是任意形状，包括按业务分段的一级前缀：
//
//	/v1/images/generations/async    默认形状，与同步入口区分
//	/jimeng/v1/images/generations   按业务分段，biz 段由运营在渠道里写死
//
// 匹配是逐字相等（只有 {model} 当占位符），biz 段不是通配符：即梦的渠道
// 只接 /jimeng/...，不会把海螺的流量一起接走。
func (c *AdvancedAsyncConfig) SupportsIncomingPath(requestPath string) bool {
	if c == nil || requestPath == "" {
		return false
	}
	// Older configs may still list a sync entry; never let it match.
	if IsAdvancedAsyncReservedSyncPath(requestPath) {
		return false
	}
	for _, incoming := range c.IncomingPaths {
		// Share the synchronous route matcher so {model} templates and the
		// Gemini :generateContent equivalence behave identically in both
		// route tables.
		if matchAdvancedCustomIncomingPath(strings.TrimSpace(incoming), requestPath) {
			return true
		}
	}
	return false
}

// NormalizedProtocol returns the protocol name with the empty value folded to
// custom, so configs written before the field existed keep working.
func (c *AdvancedAsyncConfig) NormalizedProtocol() string {
	if c == nil {
		return AdvancedAsyncProtocolCustom
	}
	switch protocol := strings.ToLower(strings.TrimSpace(c.Protocol)); protocol {
	case AdvancedAsyncProtocolImages, AdvancedAsyncProtocolArk:
		return protocol
	default:
		return AdvancedAsyncProtocolCustom
	}
}

// IsImageProtocol reports whether the channel speaks the built-in Images shape.
func (c *AdvancedAsyncConfig) IsImageProtocol() bool {
	return c != nil && c.NormalizedProtocol() == AdvancedAsyncProtocolImages
}

// SyncBridgeServes reports whether the synchronous Images entry is answered by
// this channel's task API on the client's behalf.
//
// It is deliberately separate from SupportsIncomingPath. That method refuses
// the synchronous paths so an operator cannot declare them as inbound entries;
// the guard exists because a channel that lists them would be picked for plain
// synchronous traffic that this type cannot serve. The bridge is the same
// decision made in code instead of configuration: the gateway owns the path,
// and only a channel that enabled the bridge claims it.
func (c *AdvancedAsyncConfig) SyncBridgeServes(requestPath string) bool {
	if c == nil || c.SyncBridge == nil || !c.SyncBridge.Enabled {
		return false
	}
	if !c.IsImageProtocol() {
		return false
	}
	return strings.TrimSpace(requestPath) == AdvancedAsyncSyncImagesPath
}

// ServesClientPath reports whether a type-8001 channel serves this client path
// through either of its two entries: the paths it publishes in
// incoming_paths, or the synchronous Images entry the sync bridge claims on
// its behalf.
//
// 这两个入口是同一问题的两半，调用方要回答「这条渠道能不能服务这个客户端
// 路径」时只该问这一处。分两次调用会让每加一种入口都漏掉一个调用点：
// channelMatchesFilter 之前正是把 SupportsIncomingPath 与 SyncBridgeServes
// 并排写在一起，任何一处调整判断顺序都要改两个地方。
func (c *AdvancedAsyncConfig) ServesClientPath(requestPath string) bool {
	if c == nil {
		return false
	}
	return c.SupportsIncomingPath(requestPath) || c.SyncBridgeServes(requestPath)
}

// SyncBridgeWait is how long the gateway waits for the task before answering
// with the accepted shape. Zero disables waiting.
func (c *AdvancedAsyncConfig) SyncBridgeWait() time.Duration {
	if c == nil || c.SyncBridge == nil || !c.SyncBridge.Enabled {
		return 0
	}
	seconds := min(c.SyncBridge.MaxWaitSeconds, AdvancedAsyncSyncBridgeMaxWaitSeconds)
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

// SyncBridgePollInterval is the delay between two upstream queries while
// waiting. A configuration written before the field existed falls back to the
// default instead of polling as fast as the loop allows.
func (c *AdvancedAsyncConfig) SyncBridgePollInterval() time.Duration {
	interval := AdvancedAsyncSyncBridgeDefaultPollIntervalMS
	if c != nil && c.SyncBridge != nil &&
		c.SyncBridge.PollIntervalMS >= AdvancedAsyncSyncBridgeMinPollIntervalMS &&
		c.SyncBridge.PollIntervalMS <= AdvancedAsyncSyncBridgeMaxPollIntervalMS {
		interval = c.SyncBridge.PollIntervalMS
	}
	return time.Duration(interval) * time.Millisecond
}

// IsEnabled reports whether the channel carries an async configuration.
func (c *AdvancedAsyncConfig) IsEnabled() bool {
	if c == nil {
		return false
	}
	// 内置上游自带端点，submit/query 留空是它的正常形态。只看那两段会把
	// 一条完全可用的渠道判成「未配置」——症状是保存时回
	// "advanced_async is required for this channel type"，而配置明明写全了。
	if strings.TrimSpace(c.Upstream) != "" {
		return true
	}
	return c.Submit.UpstreamPath != "" || c.Query.UpstreamPath != ""
}

// Validate rejects an async configuration the driver cannot execute. It must
// run at save time so a broken channel never receives traffic.
func (c *AdvancedAsyncConfig) Validate() error {
	if c == nil {
		return nil
	}
	// 内置上游（Upstream 非空）自带端点、动作、签名与字段路径，submit/query
	// 那两段留空是合法的：它们描述的是"自定义"这一支。二者仍可共存，切回
	// 自定义时不用重填。
	builtin := strings.TrimSpace(c.Upstream) != ""
	if !builtin && c.Submit.UpstreamPath == "" && c.Query.UpstreamPath == "" {
		return fmt.Errorf("advanced_async requires submit.upstream_path and query.upstream_path")
	}
	switch protocol := strings.ToLower(strings.TrimSpace(c.Protocol)); protocol {
	case "":
		c.Protocol = AdvancedAsyncProtocolCustom
	case AdvancedAsyncProtocolImages, AdvancedAsyncProtocolArk, AdvancedAsyncProtocolCustom:
		c.Protocol = protocol
	default:
		return fmt.Errorf("advanced_async.protocol is not supported: %s", c.Protocol)
	}
	for index, incoming := range c.IncomingPaths {
		trimmed := strings.TrimSpace(incoming)
		if !strings.HasPrefix(trimmed, "/") {
			return fmt.Errorf("advanced_async.incoming_paths[%d] must start with /", index)
		}
		if strings.Contains(trimmed, "?") {
			return fmt.Errorf("advanced_async.incoming_paths[%d] must not include query", index)
		}
		// 入站路径除非带 {model} 否则是逐字相等：尾斜杠会让
		// /jimeng/v1/images/generations/ 与 /jimeng/v1/images/generations
		// 变成两条不同的路径——保存时不报错，客户端却永远拿不到任务号。
		if trimmed != "/" {
			trimmed = strings.TrimRight(trimmed, "/")
		}
		if trimmed == "" || strings.Contains(trimmed, "//") {
			return fmt.Errorf("advanced_async.incoming_paths[%d] is not a valid path", index)
		}
		c.IncomingPaths[index] = trimmed
		if IsAdvancedAsyncReservedSyncPath(trimmed) {
			return fmt.Errorf("advanced_async.incoming_paths must not reuse the synchronous endpoint %s", trimmed)
		}
	}

	if !builtin {
		submitMethod, err := normalizeAdvancedAsyncMethod(c.Submit.Method, "POST", []string{"POST", "PUT", "PATCH"})
		if err != nil {
			return fmt.Errorf("advanced_async.submit.%w", err)
		}
		c.Submit.Method = submitMethod
		contentType := strings.ToLower(strings.TrimSpace(c.Submit.ContentType))
		switch contentType {
		case "":
			c.Submit.ContentType = AdvancedAsyncContentTypeJSON
		case AdvancedAsyncContentTypeJSON, AdvancedAsyncContentTypeMultipart:
			c.Submit.ContentType = contentType
		default:
			return fmt.Errorf("advanced_async.submit.content_type must be json or multipart: %s", c.Submit.ContentType)
		}
		if err := validateAdvancedAsyncTarget("submit", c.Submit.UpstreamPath); err != nil {
			return err
		}
		if err := validateAdvancedCustomRouteAuth(0, c.Submit.Auth); err != nil {
			return err
		}

		queryMethod, err := normalizeAdvancedAsyncMethod(c.Query.Method, "GET", []string{"GET", "POST"})
		if err != nil {
			return fmt.Errorf("advanced_async.query.%w", err)
		}
		c.Query.Method = queryMethod
		if err := validateAdvancedAsyncTarget("query", c.Query.UpstreamPath); err != nil {
			return err
		}
		location := strings.ToLower(strings.TrimSpace(c.Query.TaskIDLocation))
		switch location {
		case "":
			c.Query.TaskIDLocation = AdvancedAsyncTaskIDQuery
		case AdvancedAsyncTaskIDQuery, AdvancedAsyncTaskIDPath:
			c.Query.TaskIDLocation = location
		default:
			return fmt.Errorf("advanced_async.query.task_id_location must be query or path: %s", c.Query.TaskIDLocation)
		}
		if c.Query.TaskIDParam == "" {
			c.Query.TaskIDParam = advancedAsyncDefaultTaskIDParam
		}
		if c.Query.TaskIDLocation == AdvancedAsyncTaskIDPath && !strings.Contains(c.Query.UpstreamPath, "{task_id}") {
			return fmt.Errorf("advanced_async.query.upstream_path must contain {task_id} when task_id_location is path")
		}
		if err := validateAdvancedCustomRouteAuth(0, c.Query.Auth); err != nil {
			return err
		}

		if len(c.Fields.TaskIDCandidates()) == 0 {
			return fmt.Errorf("advanced_async.fields.task_id_path or task_id_paths is required")
		}
		if len(c.Fields.StatusPath) == 0 {
			return fmt.Errorf("advanced_async.fields.status_path is required")
		}
		for name, path := range map[string][]string{
			"task_id_path":    c.Fields.TaskIDPath,
			"status_path":     c.Fields.StatusPath,
			"result_url_path": c.Fields.ResultURLPath,
			"progress_path":   c.Fields.ProgressPath,
			"error_path":      c.Fields.ErrorPath,
		} {
			if err := validateAdvancedAsyncFieldPath(name, path); err != nil {
				return err
			}
		}
		for index, path := range c.Fields.TaskIDPaths {
			// An empty alternative would be returned by TaskIDCandidates only after
			// being dropped, so it never reaches the parser; reject it at save time
			// instead of silently ignoring a line the operator wrote.
			if len(path) == 0 {
				return fmt.Errorf("advanced_async.fields.task_id_paths[%d] is empty", index)
			}
			if err := validateAdvancedAsyncFieldPath(fmt.Sprintf("task_id_paths[%d]", index), path); err != nil {
				return err
			}
		}
		for vendorStatus, gatewayStatus := range c.Fields.StatusMap {
			if strings.TrimSpace(vendorStatus) == "" {
				return fmt.Errorf("advanced_async.fields.status_map contains an empty vendor status")
			}
			if !IsAdvancedAsyncTaskStatus(gatewayStatus) {
				return fmt.Errorf("advanced_async.fields.status_map[%s] is not a task status: %s", vendorStatus, gatewayStatus)
			}
		}
	}

	if c.SyncBridge != nil && c.SyncBridge.Enabled {
		// The bridge answers the synchronous Images entry, so it has no
		// meaning for a protocol whose client contract is a task object.
		if !c.IsImageProtocol() {
			return fmt.Errorf("advanced_async.sync_bridge is only supported for the images protocol")
		}
		if c.SyncBridge.MaxWaitSeconds <= 0 || c.SyncBridge.MaxWaitSeconds > AdvancedAsyncSyncBridgeMaxWaitSeconds {
			return fmt.Errorf(
				"advanced_async.sync_bridge.max_wait_seconds must be between 1 and %d",
				AdvancedAsyncSyncBridgeMaxWaitSeconds,
			)
		}
		switch interval := c.SyncBridge.PollIntervalMS; {
		case interval == 0:
			c.SyncBridge.PollIntervalMS = AdvancedAsyncSyncBridgeDefaultPollIntervalMS
		case interval < AdvancedAsyncSyncBridgeMinPollIntervalMS || interval > AdvancedAsyncSyncBridgeMaxPollIntervalMS:
			return fmt.Errorf(
				"advanced_async.sync_bridge.poll_interval_ms must be between %d and %d",
				AdvancedAsyncSyncBridgeMinPollIntervalMS,
				AdvancedAsyncSyncBridgeMaxPollIntervalMS,
			)
		}
	}

	if c.Billing.DefaultSeconds < 0 {
		return fmt.Errorf("advanced_async.billing.default_seconds must not be negative")
	}
	if c.Billing.TokenFallbackPrice < 0 {
		return fmt.Errorf("advanced_async.billing.token_fallback_price must not be negative")
	}
	// APIDUO:billing-factors:BEGIN
	if err := ValidateAdvancedAsyncBillingFactors(c.Billing.Factors); err != nil {
		return err
	}
	// APIDUO:billing-factors:END
	return nil
}

// IsAdvancedAsyncTaskStatus reports whether value is a gateway task status.
func IsAdvancedAsyncTaskStatus(value string) bool {
	switch value {
	case "NOT_START", "SUBMITTED", "QUEUED", "IN_PROGRESS", "SUCCESS", "FAILURE", "UNKNOWN":
		return true
	default:
		return false
	}
}

// NormalizeAdvancedAsyncStatus maps a vendor status to a gateway task status.
// Configured entries win; otherwise common vendor vocabulary is recognized.
// An unrecognized value is UNKNOWN, which the poller treats as non-terminal.
func (f AdvancedAsyncFields) NormalizeAdvancedAsyncStatus(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "UNKNOWN"
	}
	for vendorStatus, gatewayStatus := range f.StatusMap {
		if strings.EqualFold(strings.TrimSpace(vendorStatus), trimmed) {
			return gatewayStatus
		}
	}
	switch strings.ToLower(trimmed) {
	case "success", "succeeded", "completed", "complete", "done", "finished":
		return "SUCCESS"
	case "failure", "failed", "fail", "error", "cancelled", "canceled", "expired":
		return "FAILURE"
	case "queued", "pending", "waiting", "created":
		return "QUEUED"
	case "running", "processing", "in_progress", "inprogress", "started", "generating":
		return "IN_PROGRESS"
	case "submitted":
		return "SUBMITTED"
	default:
		return "UNKNOWN"
	}
}

// LookupAdvancedAsyncPath reads a nested value out of decoded vendor JSON.
// Object keys and array indexes are both addressed by path segment.
func LookupAdvancedAsyncPath(root any, path []string) (any, bool) {
	current := root
	for _, segment := range path {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			return nil, false
		}
		switch node := current.(type) {
		case map[string]any:
			value, ok := node[segment]
			if !ok {
				return nil, false
			}
			current = value
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) {
				return nil, false
			}
			current = node[index]
		default:
			return nil, false
		}
	}
	return current, true
}

// AdvancedAsyncStringAt reads a path and renders the value as a string.
func AdvancedAsyncStringAt(root any, path []string) (string, bool) {
	value, ok := LookupAdvancedAsyncPath(root, path)
	if !ok || value == nil {
		return "", false
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed), true
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(typed), true
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", typed)), true
	}
}

func normalizeAdvancedAsyncMethod(method string, fallback string, allowed []string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(method))
	if normalized == "" {
		return fallback, nil
	}
	for _, candidate := range allowed {
		if normalized == candidate {
			return normalized, nil
		}
	}
	return "", fmt.Errorf("method must be one of %s: %s", strings.Join(allowed, ", "), method)
}

func validateAdvancedAsyncTarget(field string, target string) error {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return fmt.Errorf("advanced_async.%s.upstream_path is required", field)
	}
	if strings.HasPrefix(trimmed, "/") {
		if strings.HasPrefix(trimmed, "//") {
			return fmt.Errorf("advanced_async.%s.upstream_path must be a full URL or a path starting with /", field)
		}
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("advanced_async.%s.upstream_path must be a full URL or a path starting with /", field)
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("advanced_async.%s.upstream_path must use http or https", field)
	}
	return nil
}

func validateAdvancedAsyncFieldPath(name string, path []string) error {
	for index, segment := range path {
		if strings.TrimSpace(segment) == "" {
			return fmt.Errorf("advanced_async.fields.%s[%d] is empty", name, index)
		}
	}
	return nil
}
