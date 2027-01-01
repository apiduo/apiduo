package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// Volcengine SMS Verification (火山引擎短信验码: SendSmsVerifyCode / CheckSmsVerifyCode)
// Docs: https://www.volcengine.com/docs/6361/171579 & /171580
// Version: 2020-01-01, Service: volcSMS, Region: cn-north-1, Endpoint: sms.volcengineapi.com
// ─────────────────────────────────────────────────────────────────────────────

const (
	SMSProviderAliyunPNVS = "aliyun_pnvs"
	SMSProviderVolc       = "volc"

	volcDefaultEndpoint = "sms.volcengineapi.com"
	volcDefaultRegion   = "cn-north-1"
	volcServiceName     = "volcSMS"
	volcAPIVersion      = "2020-01-01"
	volcDefaultScene    = "APIDUO"
)

func NormalizeSMSProvider(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", SMSProviderAliyunPNVS:
		return SMSProviderAliyunPNVS, nil
	case SMSProviderVolc:
		return SMSProviderVolc, nil
	default:
		return "", errors.New("sms_provider 仅支持 aliyun_pnvs 或 volc")
	}
}

type volcCredentials struct {
	AccessKeyID     string
	AccessKeySecret string
}

func (c volcCredentials) valid() bool {
	return strings.TrimSpace(c.AccessKeyID) != "" && strings.TrimSpace(c.AccessKeySecret) != ""
}

func volcHMACSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func volcSHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func volcSignQuery(q url.Values) string {
	return strings.ReplaceAll(q.Encode(), "+", "%20")
}

// volcBuildSignedRequest constructs an authenticated POST request following the exact
// volc-sdk-golang/base signing algorithm (HMAC-SHA256, v4).
func volcBuildSignedRequest(ctx context.Context, endpoint, region, action string, body []byte, cred volcCredentials, now time.Time) (*http.Request, error) {
	if !cred.valid() {
		return nil, errors.New("volc credentials missing")
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		endpoint = volcDefaultEndpoint
	}
	// Allow admin to paste full URL or bare host safely:
	endpoint = strings.TrimPrefix(endpoint, "https://")
	endpoint = strings.TrimPrefix(endpoint, "http://")
	endpoint = strings.TrimRight(strings.Split(endpoint, "/")[0], " ")
	if endpoint == "" {
		endpoint = volcDefaultEndpoint
	}
	region = strings.TrimSpace(region)
	if region == "" {
		region = volcDefaultRegion
	}

	nowUTC := now.UTC()
	xDate := nowUTC.Format("20060102T150405Z")
	shortDate := nowUTC.Format("20060102")
	bodyHash := volcSHA256Hex(body)

	q := url.Values{}
	q.Set("Action", action)
	q.Set("Version", volcAPIVersion)
	queryStr := volcSignQuery(q)

	canonicalHeaders := "content-type:application/json\n" +
		"host:" + endpoint + "\n" +
		"x-content-sha256:" + bodyHash + "\n" +
		"x-date:" + xDate + "\n"
	signedHeaders := "content-type;host;x-content-sha256;x-date"
	canonicalRequest := "POST\n/\n" + queryStr + "\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + bodyHash

	credScope := shortDate + "/" + region + "/" + volcServiceName + "/request"
	stringToSign := "HMAC-SHA256\n" + xDate + "\n" + credScope + "\n" + volcSHA256Hex([]byte(canonicalRequest))

	kDate := volcHMACSHA256([]byte(cred.AccessKeySecret), shortDate)
	kRegion := volcHMACSHA256(kDate, region)
	kService := volcHMACSHA256(kRegion, volcServiceName)
	kSigning := volcHMACSHA256(kService, "request")
	signature := hex.EncodeToString(volcHMACSHA256(kSigning, stringToSign))

	authHeader := "HMAC-SHA256 Credential=" + cred.AccessKeyID + "/" + credScope +
		", SignedHeaders=" + signedHeaders + ", Signature=" + signature

	u := "https://" + endpoint + "/?" + queryStr
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = endpoint
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Date", xDate)
	req.Header.Set("X-Content-Sha256", bodyHash)
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Accept", "application/json")
	return req, nil
}

var volcHTTPClient = &http.Client{Timeout: 6 * time.Second}

func volcCallAPI(ctx context.Context, cred volcCredentials, endpoint, action string, payload any) ([]byte, int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	// Note: SmsVerifyCodeRequest uses struct field order matching official SDK.
	_ = ctx
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := volcBuildSignedRequest(reqCtx, endpoint, volcDefaultRegion, action, body, cred, time.Now())
	if err != nil {
		return nil, 0, err
	}
	resp, err := volcHTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return raw, resp.StatusCode, nil
}

type volcErrorMetadata struct {
	Code      string `json:"Code"`
	CodeN     int    `json:"CodeN"`
	Message   string `json:"Message"`
	RequestId string `json:"RequestId"`
}

// volcParseResponseMeta extracts ResponseMetadata.Error if present (Volc often returns
// business errors with HTTP 200 and Error.Code != "" or error codes like RE:0004).
func volcParseResponseMeta(raw []byte) (meta *volcErrorMetadata, err error) {
	var probe struct {
		ResponseMetadata struct {
			Error *volcErrorMetadata `json:"Error"`
		} `json:"ResponseMetadata"`
	}
	if uErr := json.Unmarshal(raw, &probe); uErr != nil {
		return nil, fmt.Errorf("invalid JSON response")
	}
	if probe.ResponseMetadata.Error != nil && strings.TrimSpace(probe.ResponseMetadata.Error.Code) != "" {
		return probe.ResponseMetadata.Error, nil
	}
	return nil, nil
}

type volcSMSSender struct {
	cred       volcCredentials
	smsAccount string
	sign       string
	templateID string
	scene      string
	endpoint   string
}

func newVolcSMSSenderFromResolved(r *ResolvedAuthCredentials) *volcSMSSender {
	scene := r.VolcScene
	if scene == "" {
		scene = volcDefaultScene
	}
	return &volcSMSSender{
		cred: volcCredentials{
			AccessKeyID:     r.VolcAccessKeyID,
			AccessKeySecret: r.VolcAccessKeySecret,
		},
		smsAccount: r.VolcSmsAccount,
		sign:       r.VolcSignName,
		templateID: r.VolcTemplateID,
		scene:      scene,
		endpoint:   r.VolcEndpoint,
	}
}

func (s *volcSMSSender) Ready() error {
	if !s.cred.valid() || s.smsAccount == "" || s.sign == "" || s.templateID == "" {
		return errors.New("Volc SMS credentials, VOLC_SMS_ACCOUNT, VOLC_SMS_SIGN or VOLC_SMS_TEMPLATE_ID missing")
	}
	if len(s.scene) > 64 {
		return errors.New("Volc Scene too long (max 64 chars)")
	}
	return nil
}

// sceneForScheme returns the Volc verification scene name.
// Verification primary keys in Volc are (SmsAccount, PhoneNumber, Scene).
// Internal apiduo scenario isolation (login vs wx_bind vs rebind) is already enforced
// by our generation counter (genPurpose) and auth_flows intent match, so a single
// configured Volc scene per account keeps send/check symmetric and within Volc length limits.
func (s *volcSMSSender) sceneForScheme(_ string) string {
	if s.scene != "" {
		return s.scene
	}
	return volcDefaultScene
}

type volcSendVerifyCodeRequest struct {
	SmsAccount  string `json:"SmsAccount"`
	Sign        string `json:"Sign"`
	TemplateID  string `json:"TemplateID"`
	PhoneNumber string `json:"PhoneNumber"`
	Tag         string `json:"Tag,omitempty"`
	UserExtCode string `json:"UserExtCode,omitempty"`
	Scene       string `json:"Scene"`
	CodeType    int32  `json:"CodeType"`
	ExpireTime  int32  `json:"ExpireTime"`
	TryCount    int32  `json:"TryCount"`
}

type volcCheckVerifyCodeRequest struct {
	SmsAccount  string `json:"SmsAccount"`
	PhoneNumber string `json:"PhoneNumber"`
	Scene       string `json:"Scene"`
	Code        string `json:"Code"`
}

func (s *volcSMSSender) Send(ctx context.Context, in SMSVerifySendInput) error {
	if err := s.Ready(); err != nil {
		return err
	}
	// Templates not starting with ST_ (e.g. S1T_ domestic verify level-1 template)
	// use ordinary SendSms with local HMAC-verified code storage.
	if !isVolcCloudVerifyTemplate(s.templateID) {
		return s.sendViaOrdinarySMS(ctx, in)
	}
	// Template variable for SendSmsVerifyCode is fixed to `code` generated by Volc cloud.
	body := volcSendVerifyCodeRequest{
		SmsAccount:  s.smsAccount,
		Sign:        s.sign,
		TemplateID:  s.templateID,
		PhoneNumber: phoneNumberDigits(in.PhoneE164),
		Scene:       s.sceneForScheme(in.SchemeName),
		CodeType:    6,
		ExpireTime:  300,
		TryCount:    5,
	}
	raw, status, err := volcCallAPI(ctx, s.cred, s.endpoint, "SendSmsVerifyCode", body)
	if err != nil {
		return fmt.Errorf("volc send network error: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("Volc 发送失败 (HTTP %d)", status)
	}
	if meta, mErr := volcParseResponseMeta(raw); mErr == nil && meta != nil {
		commonSafeLog("Volc SendSmsVerifyCode failed code=%s msg=%s", meta.Code, meta.Message)
		return fmt.Errorf("Volc 发送失败 (%s: %s)", meta.Code, meta.Message)
	}
	// Parse Result.MessageID (array of strings on official API; tolerate string too).
	var out struct {
		Result json.RawMessage `json:"Result"`
	}
	if uErr := json.Unmarshal(raw, &out); uErr != nil || len(out.Result) == 0 {
		return errors.New("Volc 发送返回异常")
	}
	var resObj struct {
		MessageID json.RawMessage `json:"MessageID"`
	}
	if json.Unmarshal(out.Result, &resObj) != nil || len(resObj.MessageID) == 0 {
		return errors.New("Volc 发送未返回 MessageID")
	}
	var ids []string
	if json.Unmarshal(resObj.MessageID, &ids) == nil && len(ids) > 0 && ids[0] != "" {
		return nil
	}
	var single string
	if json.Unmarshal(resObj.MessageID, &single) == nil && single != "" {
		return nil
	}
	return errors.New("Volc 发送未成功（MessageID 为空）")
}

func (s *volcSMSSender) Check(ctx context.Context, phoneE164, code, schemeName string) SMSVerifyCheckResult {
	if err := s.Ready(); err != nil {
		return SMSVerifyCheckResult{Err: err}
	}
	if !isVolcCloudVerifyTemplate(s.templateID) {
		return s.checkViaOrdinarySMS(ctx, phoneE164, code, schemeName)
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return SMSVerifyCheckResult{Pass: false, Code: "EMPTY"}
	}
	body := volcCheckVerifyCodeRequest{
		SmsAccount:  s.smsAccount,
		PhoneNumber: phoneNumberDigits(phoneE164),
		Scene:       s.sceneForScheme(schemeName),
		Code:        code,
	}
	raw, status, err := volcCallAPI(ctx, s.cred, s.endpoint, "CheckSmsVerifyCode", body)
	if err != nil {
		return SMSVerifyCheckResult{Err: fmt.Errorf("volc check network error: %w", err)}
	}
	if status != http.StatusOK {
		return SMSVerifyCheckResult{Err: fmt.Errorf("volc check HTTP %d", status)}
	}
	if meta, mErr := volcParseResponseMeta(raw); mErr == nil && meta != nil {
		commonSafeLog("Volc CheckSmsVerifyCode failed code=%s msg=%s", meta.Code, meta.Message)
		return SMSVerifyCheckResult{Code: meta.Code, Err: errors.New("volc check api error")}
	}
	var out struct {
		Result json.RawMessage `json:"Result"`
	}
	if uErr := json.Unmarshal(raw, &out); uErr != nil || len(out.Result) == 0 {
		return SMSVerifyCheckResult{Err: errors.New("volc check invalid response")}
	}
	var resultStr string
	if json.Unmarshal(out.Result, &resultStr) != nil {
		// tolerate numeric result (0/1/2)
		var num int
		if json.Unmarshal(out.Result, &num) == nil {
			resultStr = fmt.Sprintf("%d", num)
		}
	}
	switch resultStr {
	case "0":
		return SMSVerifyCheckResult{Pass: true, Code: "PASS"}
	case "1":
		// 1: 错误 (still within try count)
		return SMSVerifyCheckResult{Pass: false, Code: "MISMATCH"}
	case "2":
		// 2: 过期 or retry count exhausted
		return SMSVerifyCheckResult{Pass: false, Code: "EXPIRED"}
	default:
		// Unexpected result value: treat as transient error (do not burn user attempts).
		return SMSVerifyCheckResult{Err: fmt.Errorf("volc check unexpected result %q", resultStr)}
	}
}

// NewVolcSenderForAdminTest returns a real Volc sender for admin connectivity tests
// (never uses sandbox SMS).
func NewVolcSenderForAdminTest() SMSSender {
	return newVolcSMSSenderFromResolved(ResolveAuthCredentials())
}
