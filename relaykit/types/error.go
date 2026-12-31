/* APIDUO:legacy-unmarked:BEGIN */
package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// DefaultTopUpPath 是额度不足时给出的充值入口。
// 只给相对路径不拼域名：同一服务可能通过多个域名访问，
// 写死域名会让客户跳到错的地方。
const DefaultTopUpPath = "/wallet"

// TopUpHint 是额度不足时的一条可执行出路。
// 客户看到 403 时最需要知道的是「钱花完了，去哪充」，
// 而不是一句 cryptic 的 insufficient quota。
//
// 三个字段都是请求路径上已经有的值，不触发任何额外查询。
// Balance 用指针是为了区分「余额为 0」与「不知道怎么算余额」：
// 前者要如实告诉客户，后者应该省略而不是编一个数。
// 拒绝发生在请求路径上，能省一次查询就省一次——所以余额允许不填。
type TopUpHint struct {
	URL     string   `json:"url"`
	Balance *float64 `json:"balance,omitempty"`
	Hint    string   `json:"hint,omitempty"`
}

type OpenAIError struct {
	Message  string          `json:"message"`
	Type     string          `json:"type"`
	Param    string          `json:"param"`
	Code     any             `json:"code"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	// TopUp 只在额度类错误上出现。普通错误保持原样，
	// 不能因为加了这条路劲就让所有响应多一块无意义的内容。
	TopUp *TopUpHint `json:"topup,omitempty"`
}

type ClaudeError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

type ErrorType string

const (
	ErrorTypeNewAPIError     ErrorType = "new_api_error"
	ErrorTypeOpenAIError     ErrorType = "openai_error"
	ErrorTypeClaudeError     ErrorType = "claude_error"
	ErrorTypeMidjourneyError ErrorType = "midjourney_error"
	ErrorTypeGeminiError     ErrorType = "gemini_error"
	ErrorTypeRerankError     ErrorType = "rerank_error"
	ErrorTypeUpstreamError   ErrorType = "upstream_error"
)

type ErrorCode string

const (
	ErrorCodeInvalidRequest         ErrorCode = "invalid_request"
	ErrorCodeSensitiveWordsDetected ErrorCode = "sensitive_words_detected"
	ErrorCodeRequestRejected        ErrorCode = "request_rejected"
	ErrorCodeRequestPluginFailed    ErrorCode = "request_plugin_failed"
	ErrorCodeResponseRejected       ErrorCode = "response_rejected"
	ErrorCodeViolationFeeGrokCSAM   ErrorCode = "violation_fee.grok.csam"

	// new api error
	ErrorCodeCountTokenFailed   ErrorCode = "count_token_failed"
	ErrorCodeModelPriceError    ErrorCode = "model_price_error"
	ErrorCodeInvalidApiType     ErrorCode = "invalid_api_type"
	ErrorCodeJsonMarshalFailed  ErrorCode = "json_marshal_failed"
	ErrorCodeDoRequestFailed    ErrorCode = "do_request_failed"
	ErrorCodeGetChannelFailed   ErrorCode = "get_channel_failed"
	ErrorCodeGenRelayInfoFailed ErrorCode = "gen_relay_info_failed"

	// channel error
	ErrorCodeChannelNoAvailableKey        ErrorCode = "channel:no_available_key"
	ErrorCodeChannelParamOverrideInvalid  ErrorCode = "channel:param_override_invalid"
	ErrorCodeChannelHeaderOverrideInvalid ErrorCode = "channel:header_override_invalid"
	ErrorCodeChannelModelMappedError      ErrorCode = "channel:model_mapped_error"
	ErrorCodeChannelAwsClientError        ErrorCode = "channel:aws_client_error"
	ErrorCodeChannelInvalidKey            ErrorCode = "channel:invalid_key"
	ErrorCodeChannelResponseTimeExceeded  ErrorCode = "channel:response_time_exceeded"

	// client request error
	ErrorCodeReadRequestBodyFailed ErrorCode = "read_request_body_failed"
	ErrorCodeConvertRequestFailed  ErrorCode = "convert_request_failed"
	ErrorCodeAccessDenied          ErrorCode = "access_denied"

	// request error
	ErrorCodeBadRequestBody ErrorCode = "bad_request_body"

	// response error
	ErrorCodeReadResponseBodyFailed ErrorCode = "read_response_body_failed"
	ErrorCodeBadResponseStatusCode  ErrorCode = "bad_response_status_code"
	ErrorCodeBadResponse            ErrorCode = "bad_response"
	ErrorCodeBadResponseBody        ErrorCode = "bad_response_body"
	ErrorCodeEmptyResponse          ErrorCode = "empty_response"
	ErrorCodeAwsInvokeError         ErrorCode = "aws_invoke_error"
	ErrorCodeModelNotFound          ErrorCode = "model_not_found"
	ErrorCodePromptBlocked          ErrorCode = "prompt_blocked"

	// sql error
	ErrorCodeQueryDataError  ErrorCode = "query_data_error"
	ErrorCodeUpdateDataError ErrorCode = "update_data_error"

	// quota error
	ErrorCodeInsufficientUserQuota      ErrorCode = "insufficient_user_quota"
	ErrorCodePreConsumeTokenQuotaFailed ErrorCode = "pre_consume_token_quota_failed"
)

type NewAPIError struct {
	Err            error
	RelayError     any
	skipRetry      bool
	recordErrorLog *bool
	errorType      ErrorType
	errorCode      ErrorCode
	StatusCode     int
	Metadata       json.RawMessage
	topUp          *TopUpHint
	/* APIDUO:remap-hardening:BEGIN */
	// clientFacing is set only for requests whose model a channel remapped
	// under remap_hardening. It overrides the identity fields at render time
	// while Err and RelayError keep the upstream text for admin logs.
	clientFacing *ClientError
	/* APIDUO:remap-hardening:END */
}

// Unwrap enables errors.Is / errors.As to work with NewAPIError by exposing the underlying error.
func (e *NewAPIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *NewAPIError) GetErrorCode() ErrorCode {
	if e == nil {
		return ""
	}
	return e.errorCode
}

func (e *NewAPIError) GetErrorType() ErrorType {
	if e == nil {
		return ""
	}
	return e.errorType
}

func (e *NewAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		// fallback message when underlying error is missing
		return string(e.errorCode)
	}
	return e.Err.Error()
}

func (e *NewAPIError) ErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	msg := e.Error()
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

// MaskSensitiveError masks the upstream addresses of the channel that produced
// the error in the error text; see kitutil.MaskSensitiveInfo.
func (e *NewAPIError) MaskSensitiveError(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return string(e.errorCode)
	}
	return e.publicMessage(e.Err.Error(), upstreamURLs)
}

func (e *NewAPIError) publicMessage(message string, upstreamURLs []string) string {
	// APIDUO:public-error-redact:BEGIN
	if kitutil.IsNetworkError(e.Err) { // Only network errors mask wholesale.
		return kitutil.NetworkErrorMessage
	}
	// APIDUO:public-error-redact:END
	// Providers can put the address and port in separate metadata fields.
	// WithOpenAIError also includes that metadata in the formatted message.
	if len(e.Metadata) != 0 {
		var detail any
		if kitutil.Unmarshal(e.Metadata, &detail) != nil || containsNetworkErrorDetail(detail) {
			return kitutil.NetworkErrorMessage
		}
	}
	if e.errorCode == ErrorCodeCountTokenFailed {
		return message
	}
	return kitutil.MaskSensitiveInfo(message, upstreamURLs...)
}

func containsNetworkErrorDetail(detail any) bool {
	switch value := detail.(type) {
	case string:
		return kitutil.PublicErrorText(value) != value
	case []any:
		for _, item := range value {
			if containsNetworkErrorDetail(item) {
				return true
			}
		}
	case map[string]any:
		for key, item := range value {
			switch strings.ToLower(key) {
			case "ip", "hostname", "host", "address", "port":
				return true
			}
			if containsNetworkErrorDetail(item) {
				return true
			}
		}
	}
	return false
}

func (e *NewAPIError) MaskSensitiveErrorWithStatusCode(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	msg := e.MaskSensitiveError(upstreamURLs...)
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

func (e *NewAPIError) SetMessage(message string) {
	e.Err = errors.New(message)
}

// ToOpenAIError masks the upstream addresses in the message; pass those of the
// channel that produced the error, or none when no channel did.
func (e *NewAPIError) ToOpenAIError(upstreamURLs ...string) OpenAIError {
	var result OpenAIError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = openAIError
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = OpenAIError{
				Message: e.Error(),
				Type:    claudeError.Type,
				Param:   "",
				Code:    e.errorCode,
			}
		}
	default:
		result = OpenAIError{
			Message: e.Error(),
			Type:    string(e.errorType),
			Param:   "",
			Code:    e.errorCode,
		}
	}
	result.Message = e.publicMessage(result.Message, upstreamURLs)
	if result.Message == kitutil.NetworkErrorMessage {
		result.Metadata = nil
		result.Param = ""
	}
	if kitutil.PublicErrorText(result.Param) != result.Param {
		result.Param = ""
	}
	if kitutil.PublicErrorText(result.Type) != result.Type {
		result.Type = string(ErrorTypeUpstreamError)
	}
	if code := fmt.Sprint(result.Code); kitutil.PublicErrorText(code) != code || containsNetworkErrorDetail(result.Code) {
		result.Code = ErrorCodeBadResponseStatusCode
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	// 统一在这里挂出路口径：五处额度拒绝点都不必各自处理，
	// 只要构造时带上 option，序列化后自然就有。
	// 显式传入的优先（可以带余额）；否则按错误码兜底。
	// 兜底放在序列化层而不是各个调用点，是因为额度拒绝有九处，
	// 逐处加必然漏——这个仓库里已经出现过一次「只改了一半」。
	if e.topUp != nil {
		result.TopUp = e.topUp
	} else if e.errorCode == ErrorCodeInsufficientUserQuota ||
		e.errorCode == ErrorCodePreConsumeTokenQuotaFailed {
		result.TopUp = &TopUpHint{
			URL:  DefaultTopUpPath,
			Hint: "余额不足，充值后可继续调用",
		}
	}
	/* APIDUO:remap-hardening:BEGIN */
	e.applyClientFacing(&result, upstreamURLs)
	/* APIDUO:remap-hardening:END */
	return result
}

// ToClaudeError masks the upstream addresses like ToOpenAIError.
func (e *NewAPIError) ToClaudeError(upstreamURLs ...string) ClaudeError {
	var result ClaudeError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = ClaudeError{
				Message: e.Error(),
				Type:    fmt.Sprintf("%v", openAIError.Code),
			}
			if containsNetworkErrorDetail(openAIError.Code) {
				result.Type = string(ErrorTypeUpstreamError)
			}
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = claudeError
		}
	default:
		result = ClaudeError{
			Message: e.Error(),
			Type:    string(e.errorType),
		}
	}
	result.Message = e.publicMessage(result.Message, upstreamURLs)
	if kitutil.PublicErrorText(result.Type) != result.Type {
		result.Type = string(ErrorTypeUpstreamError)
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	/* APIDUO:remap-hardening:BEGIN */
	e.applyClientFacingClaude(&result, upstreamURLs)
	if e.clientFacing == nil && strings.HasPrefix(string(e.errorCode), "coding_") {
		result.Type = claudeCodingPlanErrorType(e.StatusCode)
	}
	/* APIDUO:remap-hardening:END */
	return result
}

type NewAPIErrorOptions func(*NewAPIError)

func NewError(err error, errorCode ErrorCode, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	e := &NewAPIError{
		Err:        err,
		RelayError: nil,
		errorType:  ErrorTypeNewAPIError,
		StatusCode: http.StatusInternalServerError,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func NewOpenAIError(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		if newErr.RelayError == nil {
			openaiError := OpenAIError{
				Message: newErr.Error(),
				Type:    string(errorCode),
				Code:    errorCode,
			}
			newErr.RelayError = openaiError
		}
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	openaiError := OpenAIError{
		Message: err.Error(),
		Type:    string(errorCode),
		Code:    errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func InitOpenAIError(errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	openaiError := OpenAIError{
		Type: string(errorCode),
		Code: errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func NewErrorWithStatusCode(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	e := &NewAPIError{
		Err: err,
		RelayError: OpenAIError{
			Message: err.Error(),
			Type:    string(errorCode),
		},
		errorType:  ErrorTypeNewAPIError,
		StatusCode: statusCode,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}

	return e
}

func WithOpenAIError(openAIError OpenAIError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	code, ok := openAIError.Code.(string)
	if !ok {
		if openAIError.Code != nil {
			code = fmt.Sprintf("%v", openAIError.Code)
		} else {
			code = "unknown_error"
		}
	}
	if openAIError.Type == "" {
		openAIError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: openAIError,
		errorType:  ErrorTypeOpenAIError,
		StatusCode: statusCode,
		Err:        errors.New(openAIError.Message),
		errorCode:  ErrorCode(code),
	}
	// OpenRouter
	if len(openAIError.Metadata) > 0 {
		openAIError.Message = fmt.Sprintf("%s (%s)", openAIError.Message, openAIError.Metadata)
		e.Metadata = openAIError.Metadata
		e.RelayError = openAIError
		e.Err = errors.New(openAIError.Message)
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func WithClaudeError(claudeError ClaudeError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	if claudeError.Type == "" {
		claudeError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: claudeError,
		errorType:  ErrorTypeClaudeError,
		StatusCode: statusCode,
		Err:        errors.New(claudeError.Message),
		errorCode:  ErrorCode(claudeError.Type),
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func IsChannelError(err *NewAPIError) bool {
	if err == nil {
		return false
	}
	return strings.HasPrefix(string(err.errorCode), "channel:")
}

func IsSkipRetryError(err *NewAPIError) bool {
	if err == nil {
		return false
	}

	return err.skipRetry
}

func ErrOptionWithSkipRetry() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.skipRetry = true
	}
}

func ErrOptionWithNoRecordErrorLog() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.recordErrorLog = kitutil.GetPointer(false)
	}
}

func ErrOptionWithTopUp(hint TopUpHint) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.topUp = &hint
	}
}

func ErrOptionWithStatusCode(statusCode int) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.StatusCode = statusCode
	}
}

func ErrOptionWithHideErrMsg(replaceStr string) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		// APIDUO:hide-upstream-error:BEGIN
		// 原始传输错误可能包含带凭据的 URL，调试模式下也不输出。
		e.Err = errors.New(replaceStr)
		// APIDUO:hide-upstream-error:END
	}
}

func IsRecordErrorLog(e *NewAPIError) bool {
	if e == nil {
		return false
	}
	if e.recordErrorLog == nil {
		// default to true if not set
		return true
	}
	return *e.recordErrorLog
}

/* APIDUO:legacy-unmarked:END */
