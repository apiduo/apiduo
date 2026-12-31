package middleware

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// Modes: off (default) | warn | enforce.
//   - off: no contract param enforcement; async single-image n>1 guard still active when enabled.
//   - warn: checks contracts with Source=="contract" OR Verified, emits X-Apiduo-Contract-Warn header + server log, never blocks or mutates body.
//   - enforce: only hard-blocks on Source=="contract" (operator explicit delta saved for this model).
//     Template-derived contracts never block requests (prevents model_mapping mismatches from false rejections).
const contractEnforceEnv = "APIDUO_CONTRACT_ENFORCE"

var contractGuardWarningsTotal atomic.Int64

func ContractEnforceMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(contractEnforceEnv))) {
	case "warn":
		return "warn"
	case "enforce":
		return "enforce"
	default:
		return "off"
	}
}

func asyncImageRejectMultiEnabled() bool {
	return strings.ToLower(strings.TrimSpace(os.Getenv("APIDUO_ASYNC_IMAGE_ALLOW_MULTI_N"))) != "true"
}

// ContractGuardBeforeRoute runs INSIDE Distribute() before channel selection and quota pre-consume.
// Why inside Distribute rather than engine.Use:
//   - TokenAuth/UserAuth has already authenticated and rejected bad/disabled credentials;
//   - DecompressRequestMiddleware and BodyStorageCleanup have already run;
//   - No anonymous request can force us to buffer large request bodies before auth;
//   - Errors use gateway abortWithOpenAiMessage (request-id, plugin error shape) consistently.
func ContractGuardBeforeRoute(c *gin.Context, modelRequest *ModelRequest) (bool, int, string, types.ErrorCode) {
	if c == nil || c.Request == nil || strings.ToUpper(c.Request.Method) != http.MethodPost {
		return false, 0, "", ""
	}
	// Never inspect multipart or non-JSON payloads (binary uploads, file streams, etc.).
	if ct := strings.ToLower(strings.TrimSpace(c.Request.Header.Get("Content-Type"))); ct != "" && !strings.Contains(ct, "application/json") {
		return false, 0, "", ""
	}

	rawPath := c.Request.URL.Path
	clientPath := clientRequestPath(c)
	isAsyncSubmit := isAsyncImageSubmitRequest(c, clientPath)
	// Use the rewritten canonical URL.Path for operation lookup on /pg/contract routes;
	// clientPath only carries the Playground wrapper (/pg/contract/sync or /pg/contract/async-images).
	guardPath := rawPath
	opTarget := contractTargetForRequest(http.MethodPost, guardPath)
	if isAsyncSubmit {
		guardPath = endpoint.AsyncImageSubmitPath
		opTarget = "images.generate"
	}
	if opTarget == "" {
		return false, 0, "", ""
	}

	// 1. Async single-image hard guard (pre-consume, after auth).
	if isAsyncSubmit && asyncImageRejectMultiEnabled() {
		if raw, ok := peekRequestBody(c); ok {
			if nVal, present := jsonFieldFloat(raw, "n"); present && nVal > 1 {
				return true, http.StatusBadRequest,
					fmt.Sprintf("Asynchronous image tasks deliver one image per task (n max 1); got n=%g. Submit parallel requests instead.", nVal),
					"async_image_n_must_be_1"
			}
		}
	}

	mode := ContractEnforceMode()
	if mode == "off" {
		return false, 0, "", ""
	}

	raw, ok := peekRequestBody(c)
	if !ok {
		return false, 0, "", ""
	}
	bodyMap, ok := decodeMap(raw)
	if !ok {
		// Invalid JSON is handled by the downstream DTO parser; guard never produces a format error of its own.
		return false, 0, "", ""
	}

	modelName := ""
	if modelRequest != nil && strings.TrimSpace(modelRequest.Model) != "" {
		modelName = strings.TrimSpace(modelRequest.Model)
	}
	if modelName == "" {
		if v, exists := bodyMap["model"].(string); exists {
			modelName = strings.TrimSpace(v)
		}
	}
	if modelName == "" {
		modelName = strings.TrimSpace(c.GetString("original_model"))
	}
	if modelName == "" {
		return false, 0, "", ""
	}

	var matched *modelregistry.ContractSummary
	for _, row := range model.GetPricing() {
		if row.ModelName != modelName {
			continue
		}
		for j := range row.OperationContracts {
			cand := &row.OperationContracts[j]
			if cand.Operation != opTarget {
				continue
			}
			// Sync/async execution mode must match the request being served:
			// an async-only contract (n.max=1, response_format=url) must never block or pass a sync request.
			if opTarget == "images.generate" && cand.Async != isAsyncSubmit {
				continue
			}
			if matched == nil || (cand.Source == "contract" && matched.Source != "contract") {
				matched = cand
			}
		}
		break
	}
	if matched == nil {
		return false, 0, "", ""
	}
	eligible := matched.Source == "contract" || (mode == "warn" && matched.Verified)
	if !eligible {
		return false, 0, "", ""
	}

	// Fold aspect_ratio into size ONLY in enforce mode on explicit operator contracts that declare size
	// but not aspect_ratio, and ONLY if the resulting size satisfies the contract's size constraints.
	// Never mutate the body in warn mode; never delete aspect_ratio (MiniMax/Replicate/Jimeng read it natively).
	if mode == "enforce" && matched.Source == "contract" && opTarget == "images.generate" {
		if sizeParam, hasSize := matched.Params["size"]; hasSize {
			if _, hasAR := matched.Params["aspect_ratio"]; !hasAR {
				if patched, changed := foldAspectRatioIntoSizePreserving(raw, &sizeParam); changed {
					replaceRequestBodySafely(c, patched)
					// PrepareTaskPluginEndpoint ran BEFORE Distribute and cached the decoded protocol/route
					// snapshots in c.Keys. Refresh them from the new storage so plugin protocol bridges
					// (which read ContextKeyProtocolRequest, not c.Request.Body) send the updated body too.
					_ = RefreshTaskPluginRequest(c)
					raw = patched
					if updated, ok := decodeMap(patched); ok {
						bodyMap = updated
					}
				}
			}
		}
	}

	eff := effectiveFromSummary(*matched)
	validateBody := make(map[string]any, len(bodyMap)+1)
	for k, v := range bodyMap {
		validateBody[k] = v
	}
	if eff.ModelSelector == "none" {
		delete(validateBody, "model")
	} else if eff.ModelSelector == "body" {
		if _, present := validateBody["model"]; !present {
			validateBody["model"] = modelName
		}
	}
	issues := modelregistry.ValidateParams(eff, validateBody, modelregistry.ValidateOpts{
		ApplyDefaults: false, AllowSingleStringImage: true,
	})
	if len(issues) == 0 {
		return false, 0, "", ""
	}

	if mode == "warn" || matched.Source != "contract" {
		contractGuardWarningsTotal.Add(1)
		codes := make([]string, 0, len(issues))
		for _, iss := range issues {
			codes = append(codes, iss.Code)
		}
		common.SysError(common.LogText("contract validation warn model=%s op=%s codes=%s", modelName, matched.Operation, strings.Join(codes, ",")))
		c.Header("X-Apiduo-Contract-Warn", strings.Join(codes, ","))
		return false, 0, "", ""
	}

	// enforce + Source=="contract": reject BEFORE channel selection and quota pre-consume.
	iss := issues[0]
	return true, http.StatusBadRequest, iss.Message + " " + iss.Hint, types.ErrorCode(strings.ToLower(iss.Code))
}

func clientRequestPath(c *gin.Context) string {
	if p, ok := c.Request.Context().Value(constant.ApiduoClientPathKey{}).(string); ok && p != "" {
		return p
	}
	return c.Request.URL.Path
}

// peekRequestBody reads the immutable cached body bytes without moving the shared
// storage cursor and without closing/replacing c.Request.Body.
func peekRequestBody(c *gin.Context) ([]byte, bool) {
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return nil, false
	}
	raw, err := storage.Bytes()
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	return raw, true
}

func decodeMap(raw []byte) (map[string]any, bool) {
	var m map[string]any
	if err := common.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func replaceRequestBodySafely(c *gin.Context, raw []byte) {
	// Create the new storage BEFORE closing the old one, then install an independent cursor.
	stored, err := common.CreateBodyStorage(raw)
	if err != nil {
		return
	}
	reader, rerr := stored.NewReader()
	if rerr != nil {
		_ = stored.Close()
		return
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyBodyStorage, stored)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = reader
	c.Request.ContentLength = stored.Size()
	c.Request.GetBody = stored.NewReader
}

func effectiveFromSummary(s modelregistry.ContractSummary) modelregistry.Effective {
	return modelregistry.Effective{
		TemplateID: s.TemplateID, Operation: s.Operation, ModelSelector: s.ModelSelector,
		Required: s.Required, Params: s.Params,
	}
}

// isAsyncImageSubmitRequest reports whether this request is executing the asynchronous image protocol.
// Covers built-in paths (/async/v1/images/generations, /v1/images/generations/async), the Playground
// contract wrapper, and operator-declared channel incoming_paths (e.g. /jimeng/v1/images/generations)
// either before re-entry (clientPath matches) or after re-entry onto AsyncImageSubmitPath.
func isAsyncImageSubmitRequest(c *gin.Context, clientPath string) bool {
	if _, ok := endpoint.LookupAsync(clientPath); ok {
		return true
	}
	switch clientPath {
	case "/pg/contract/async-images", endpoint.AsyncImageSubmitPath, endpoint.AsyncImagePath:
		return true
	}
	// Operator-declared image incoming path rewritten onto the internal image async submit route.
	if clientPath != "" && endpoint.AsyncImageSubmitPath != "" && c.Request.URL.Path == endpoint.AsyncImageSubmitPath {
		if proto, ok := model.ApiduoAsyncIncomingProtocol(clientPath); ok && proto == constant.ApiduoAsyncProtocolImages {
			return true
		}
	}
	return false
}

func contractTargetForRequest(method, path string) string {
	if method != http.MethodPost {
		return ""
	}
	switch path {
	case "/v1/images/generations", "/async/v1/images/generations", "/v1/images/generations/async":
		return "images.generate"
	case "/v1/contents/generations/tasks":
		return "video.ark.create"
	case "/v1/chat/completions":
		return "chat.completions"
	case "/v1/messages":
		return "messages.create"
	case "/v1/responses":
		return "responses.create"
	case "/v1/embeddings":
		return "embeddings.create"
	case "/v1/rerank":
		return "rerank"
	case "/v1/audio/speech":
		return "audio.speech"
	case "/v1/tools/search":
		return "tools.search"
	case "/v1/tools/fetch":
		return "tools.fetch"
	}
	return ""
}

func jsonFieldFloat(raw []byte, key string) (float64, bool) {
	var m map[string]any
	if err := common.Unmarshal(raw, &m); err != nil {
		return 0, false
	}
	v, present := m[key]
	if !present {
		return 0, false
	}
	n, ok := v.(float64)
	return n, ok
}

// foldAspectRatioIntoSizePreserving converts a top-level aspect_ratio into a WxH size string
// WITHOUT deleting aspect_ratio (downstream adaptors like MiniMax read Extra["aspect_ratio"]
// directly). When size is already set, it leaves size untouched and keeps aspect_ratio.
func foldAspectRatioIntoSizePreserving(raw []byte, sizeParam *modelregistry.EffectiveParam) ([]byte, bool) {
	m, ok := decodeMap(raw)
	if !ok {
		return raw, false
	}
	ar, ok := m["aspect_ratio"].(string)
	if !ok || strings.TrimSpace(ar) == "" {
		return raw, false
	}
	if ld, ok := m["layer_decomposition"].(bool); ok && ld {
		return raw, false
	}
	if existing, has := m["size"].(string); has && strings.TrimSpace(existing) != "" {
		return raw, false
	}
	w, h, ok := parseRatioParts(ar)
	if !ok {
		return raw, false
	}
	const targetArea = 1048576.0
	pw := roundToMultiple16(math.Sqrt(targetArea * w / h))
	ph := roundToMultiple16(math.Sqrt(targetArea * h / w))
	candidate := fmt.Sprintf("%dx%d", pw, ph)
	if sizeParam != nil && !sizeParam.AcceptsValue(candidate) {
		return raw, false
	}
	m["size"] = candidate
	enc, err := common.Marshal(m)
	if err != nil {
		return raw, false
	}
	return enc, true
}

func parseRatioParts(s string) (float64, float64, bool) {
	left, right, found := strings.Cut(strings.TrimSpace(s), ":")
	if !found || strings.Contains(right, ":") {
		return 0, 0, false
	}
	w, err1 := strconv.ParseFloat(strings.TrimSpace(left), 64)
	h, err2 := strconv.ParseFloat(strings.TrimSpace(right), 64)
	if err1 != nil || err2 != nil || math.IsNaN(w) || math.IsNaN(h) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return 0, 0, false
	}
	if w <= 0 || h <= 0 || w > 64 || h > 64 {
		return 0, 0, false
	}
	return w, h, true
}

func roundToMultiple16(v float64) int {
	n := int(math.Round(v/16.0)) * 16
	if n < 64 {
		return 64
	}
	return n
}
