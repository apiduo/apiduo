package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// ─────────────────────────────────────────────────────────────────────────────
// Alibaba Cloud OpenAPI V3 (ACS3-HMAC-SHA256) lightweight signer (no external SDK bloat)
// ─────────────────────────────────────────────────────────────────────────────

type aliyunCredentials struct {
	AccessKeyID     string
	AccessKeySecret string
}

func (c aliyunCredentials) valid() bool {
	return strings.TrimSpace(c.AccessKeyID) != "" && strings.TrimSpace(c.AccessKeySecret) != ""
}

func newAliyunNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func acs3CanonicalURI(path string) string {
	if path == "" {
		return "/"
	}
	return path
}

// acs3PercentEncode follows RFC 3986 used by ACS3 query canonicalization.
func acs3PercentEncode(s string) string {
	u := url.PathEscape(s)
	u = strings.ReplaceAll(u, "+", "%20")
	u = strings.ReplaceAll(u, "*", "%2A")
	u = strings.ReplaceAll(u, "%7E", "~")
	return u
}

func acs3CanonicalQuery(params map[string]string) string {
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte('&')
		}
		sb.WriteString(acs3PercentEncode(k))
		sb.WriteByte('=')
		sb.WriteString(acs3PercentEncode(params[k]))
	}
	return sb.String()
}

func aliyunSignedRequest(ctx context.Context, method, endpoint string, params map[string]string, paramsInQuery bool, version, action string, cred aliyunCredentials, timeout time.Duration) ([]byte, int, error) {
	if !cred.valid() {
		return nil, 0, errors.New("aliyun credentials are not configured")
	}
	var bodyBytes []byte
	canonicalQuery := ""
	contentType := ""
	if paramsInQuery {
		canonicalQuery = acs3CanonicalQuery(params)
	} else {
		// application/x-www-form-urlencoded body, sorted by key
		q := make(url.Values, len(params))
		for k, v := range params {
			q.Set(k, v)
		}
		bodyBytes = []byte(q.Encode())
		contentType = "application/x-www-form-urlencoded"
	}
	bodyHash := sha256.Sum256(bodyBytes)
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	nonce, err := newAliyunNonce()
	if err != nil {
		return nil, 0, err
	}
	headers := map[string]string{
		"host":                  endpoint,
		"x-acs-action":          action,
		"x-acs-content-sha256":  hex.EncodeToString(bodyHash[:]),
		"x-acs-date":            now,
		"x-acs-signature-nonce": nonce,
		"x-acs-version":         version,
	}
	if contentType != "" {
		headers["content-type"] = contentType
	}
	headerKeys := make([]string, 0, len(headers))
	for k := range headers {
		headerKeys = append(headerKeys, k)
	}
	sort.Strings(headerKeys)
	var canonicalHeaders strings.Builder
	for _, k := range headerKeys {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(strings.TrimSpace(headers[k]))
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(headerKeys, ";")
	canonicalRequest := strings.Join([]string{
		method,
		acs3CanonicalURI("/"),
		canonicalQuery,
		canonicalHeaders.String(),
		signedHeaders,
		hex.EncodeToString(bodyHash[:]),
	}, "\n")
	stringToSign := "ACS3-HMAC-SHA256\n" + fmt.Sprintf("%x", sha256.Sum256([]byte(canonicalRequest)))
	mac := hmac.New(sha256.New, []byte(cred.AccessKeySecret))
	mac.Write([]byte(stringToSign))
	signature := hex.EncodeToString(mac.Sum(nil))
	authorization := fmt.Sprintf("ACS3-HMAC-SHA256 Credential=%s,SignedHeaders=%s,Signature=%s", cred.AccessKeyID, signedHeaders, signature)

	u := "https://" + endpoint + "/"
	if canonicalQuery != "" {
		u += "?" + canonicalQuery
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if len(bodyBytes) > 0 {
		reader = strings.NewReader(string(bodyBytes))
	}
	req, err := http.NewRequestWithContext(reqCtx, method, u, reader)
	if err != nil {
		return nil, 0, err
	}
	for k, v := range headers {
		if k == "host" {
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", authorization)
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return data, resp.StatusCode, err
}

// ─────────────────────────────────────────────────────────────────────────────
// SMS Verification Provider (Alibaba Cloud PNVS "SMS Verification")
// ─────────────────────────────────────────────────────────────────────────────

type SMSVerifySendInput struct {
	PhoneE164  string
	SchemeName string
}

type SMSVerifyCheckResult struct {
	Pass    bool
	Code    string
	Message string
	Err     error
}

// SMSSender abstracts PNVS so unit tests can inject deterministic mocks.
type SMSSender interface {
	Send(ctx context.Context, in SMSVerifySendInput) error
	Check(ctx context.Context, phoneE164, code, schemeName string) SMSVerifyCheckResult
}

type pnvsSMSSender struct {
	cred          aliyunCredentials
	signName      string
	templateCode  string
	endpoint      string
	templateParam string
	schemeName    string // configured PNVS scheme (empty = Aliyun default scheme)
}

func newPNVSSenderFromResolved(r *ResolvedAuthCredentials) *pnvsSMSSender {
	tplParam := r.PNVSTemplateParam
	if tplParam == "" {
		tplParam = `{"code":"##code##"}`
	}
	endpoint := r.PNVSEndpoint
	if endpoint == "" {
		endpoint = "dypnsapi.aliyuncs.com"
	}
	return &pnvsSMSSender{
		cred: aliyunCredentials{
			AccessKeyID:     r.PNVSAccessKeyID,
			AccessKeySecret: r.PNVSAccessKeySecret,
		},
		signName:      r.PNVSSignName,
		templateCode:  r.PNVSTemplateCode,
		endpoint:      endpoint,
		templateParam: tplParam,
		schemeName:    r.PNVSSchemeName,
	}
}

func (s *pnvsSMSSender) Ready() error {
	if !s.cred.valid() || s.signName == "" || s.templateCode == "" {
		return errors.New("PNVS credentials, PNVS_SIGN_NAME or PNVS_TEMPLATE_CODE missing")
	}
	return nil
}

func phoneNumberDigits(phoneE164 string) string {
	return strings.TrimPrefix(phoneE164, "+86")
}

func (s *pnvsSMSSender) Send(ctx context.Context, in SMSVerifySendInput) error {
	if err := s.Ready(); err != nil {
		return err
	}
	params := map[string]string{
		"PhoneNumber":      phoneNumberDigits(in.PhoneE164),
		"CountryCode":      "86",
		"SignName":         s.signName,
		"TemplateCode":     s.templateCode,
		"TemplateParam":    s.templateParam,
		"CodeLength":       "6",
		"CodeType":         "1",
		"DuplicatePolicy":  "1",
		"ValidTime":        "300",
		"ReturnVerifyCode": "false",
	}
	// SchemeName is optional in PNVS ("默认方案" when omitted). Only pass a cloud scheme
	// when explicitly configured (or legacy explicit non-internal scheme in tests).
	cloudScheme := s.schemeName
	if cloudScheme == "" && strings.HasPrefix(in.SchemeName, "apiduo_") == false && in.SchemeName != "" {
		cloudScheme = in.SchemeName
	}
	if cloudScheme != "" {
		params["SchemeName"] = cloudScheme
	}
	raw, status, err := aliyunSignedRequest(ctx, http.MethodPost, s.endpoint, params, true, "2017-05-25", "SendSmsVerifyCode", s.cred, 4*time.Second)
	if err != nil {
		return fmt.Errorf("pnvs send network error: %w", err)
	}
	var out struct {
		Code    string `json:"Code"`
		Message string `json:"Message"`
		Success bool   `json:"Success"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("pnvs send decode error (status=%d)", status)
	}
	if status != http.StatusOK || !out.Success {
		commonSafeLog("PNVS SendSmsVerifyCode failed code=%s status=%d", out.Code, status)
		// Public user-facing callers replace this with ErrSMSAuthUnavailable; admin test-SMS
		// endpoint surfaces the Aliyun code so Root can diagnose AK/signature/template issues.
		return fmt.Errorf("PNVS 发送失败 (HTTP %d, Code=%s)", status, out.Code)
	}
	return nil
}

func (s *pnvsSMSSender) Check(ctx context.Context, phoneE164, code, schemeName string) SMSVerifyCheckResult {
	if err := s.Ready(); err != nil {
		return SMSVerifyCheckResult{Err: err}
	}
	params := map[string]string{
		"PhoneNumber":    phoneNumberDigits(phoneE164),
		"CountryCode":    "86",
		"VerifyCode":     strings.TrimSpace(code),
		"CaseAuthPolicy": "1",
	}
	cloudScheme := s.schemeName
	if cloudScheme == "" && !strings.HasPrefix(schemeName, "apiduo_") && schemeName != "" {
		cloudScheme = schemeName
	}
	if cloudScheme != "" {
		params["SchemeName"] = cloudScheme
	}
	raw, status, err := aliyunSignedRequest(ctx, http.MethodPost, s.endpoint, params, true, "2017-05-25", "CheckSmsVerifyCode", s.cred, 4*time.Second)
	if err != nil {
		return SMSVerifyCheckResult{Err: fmt.Errorf("pnvs check network error: %w", err)}
	}
	var out struct {
		Code    string `json:"Code"`
		Success bool   `json:"Success"`
		Model   struct {
			VerifyResult string `json:"VerifyResult"`
		} `json:"Model"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return SMSVerifyCheckResult{Err: errors.New("pnvs check invalid response")}
	}
	if status != http.StatusOK || !out.Success || out.Code != "OK" {
		// API error: not a definitive wrong-code signal, treat as transient/service error.
		return SMSVerifyCheckResult{Code: out.Code, Err: errors.New("pnvs check api error")}
	}
	return SMSVerifyCheckResult{Pass: out.Model.VerifyResult == "PASS", Code: out.Model.VerifyResult}
}

type sandboxContextKey struct{}

// WithAuthSandbox marks a request context as allowed to use sandbox SMS/captcha/WeChat
// providers. Controllers set this only after common.IsSandboxHostAllowed(c.Request.Host).
func WithAuthSandbox(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sandboxContextKey{}, true)
}

func IsAuthSandboxContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(sandboxContextKey{}).(bool)
	return v
}

// sandboxSMSSender issues in-memory 6-digit codes per (scheme, phone) without any cloud call.
type sandboxSMSSender struct {
	mu         sync.Mutex
	codes      map[string]string
	lastIssued sync.Map
}

func newSandboxSMSSender() *sandboxSMSSender {
	return &sandboxSMSSender{codes: make(map[string]string)}
}

func sandboxSMSKey(scheme, phone string) string { return scheme + "|" + phone }

func (s *sandboxSMSSender) Send(_ context.Context, in SMSVerifySendInput) error {
	scheme := in.SchemeName
	if scheme == "" {
		scheme = "apiduo_login"
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	code := fmt.Sprintf("%06d", (int(b[0])<<16|int(b[1])<<8|int(b[2]))%1000000)
	s.mu.Lock()
	s.codes[sandboxSMSKey(scheme, in.PhoneE164)] = code
	s.mu.Unlock()
	s.lastIssued.Store(sandboxSMSKey(scheme, in.PhoneE164), code)
	common.SysLog(fmt.Sprintf("[AUTH-SANDBOX] SMS code for %s scheme=%s: %s", maskPhoneForLog(in.PhoneE164), scheme, code))
	return nil
}

func maskPhoneForLog(phone string) string {
	if len(phone) >= 7 {
		return phone[:5] + "****" + phone[len(phone)-4:]
	}
	return "****"
}

func (s *sandboxSMSSender) DebugCode(phoneE164, schemeName string) string {
	scheme := schemeName
	if scheme == "" {
		scheme = "apiduo_login"
	}
	if v, ok := s.lastIssued.Load(sandboxSMSKey(scheme, phoneE164)); ok {
		return v.(string)
	}
	return ""
}

func (s *sandboxSMSSender) Check(_ context.Context, phoneE164, code, schemeName string) SMSVerifyCheckResult {
	scheme := schemeName
	if scheme == "" {
		scheme = "apiduo_login"
	}
	key := sandboxSMSKey(scheme, phoneE164)
	s.mu.Lock()
	expected, ok := s.codes[key]
	s.mu.Unlock()
	if !ok {
		return SMSVerifyCheckResult{Pass: false, Code: "NO_CODE"}
	}
	if strings.TrimSpace(code) != expected {
		return SMSVerifyCheckResult{Pass: false, Code: "MISMATCH"}
	}
	s.mu.Lock()
	delete(s.codes, key)
	s.mu.Unlock()
	s.lastIssued.Delete(key)
	return SMSVerifyCheckResult{Pass: true, Code: "PASS"}
}

var (
	defaultSMSSender SMSSender = dynamicSMSSender{}
	localSandboxSMS            = newSandboxSMSSender()
)

// dynamicSMSSender routes to the configured SMS provider (DB admin settings > env).
type dynamicSMSSender struct{}

var testProviderSenders map[string]SMSSender // only set via SetProviderSenderForTest in unit tests

// SetProviderSenderForTest overrides a specific provider's sender for tests (nil clears).
func SetProviderSenderForTest(provider string, s SMSSender) {
	if testProviderSenders == nil {
		testProviderSenders = map[string]SMSSender{}
	}
	if s == nil {
		delete(testProviderSenders, provider)
	} else {
		testProviderSenders[provider] = s
	}
}

func smsSenderForProvider(provider string) SMSSender {
	if s, ok := testProviderSenders[provider]; ok && s != nil {
		return s
	}
	if provider == SMSProviderVolc {
		return newVolcSMSSenderFromResolved(ResolveAuthCredentials())
	}
	return newPNVSSenderFromResolved(ResolveAuthCredentials())
}

func (dynamicSMSSender) Send(ctx context.Context, in SMSVerifySendInput) error {
	r := ResolveAuthCredentials()
	return smsSenderForProvider(r.SMSProvider).Send(ctx, in)
}

func (dynamicSMSSender) Check(ctx context.Context, phoneE164, code, schemeName string) SMSVerifyCheckResult {
	r := ResolveAuthCredentials()
	return smsSenderForProvider(r.SMSProvider).Check(ctx, phoneE164, code, schemeName)
}

// CheckSMSCodeForProvider verifies a code using the EXACT provider recorded when the
// SMS flow was sent (prevents cross-provider check mismatch after an admin switch change).
// Empty provider (legacy flows) resolves to the currently configured default provider.
func CheckSMSCodeForProvider(ctx context.Context, phoneE164, code, schemeName, provider string) SMSVerifyCheckResult {
	if IsAuthSandboxContext(ctx) {
		return localSandboxSMS.Check(ctx, phoneE164, code, schemeName)
	}
	// Test hooks override defaultSMSSender with a mock; honor mock overrides.
	if _, isDynamic := defaultSMSSender.(dynamicSMSSender); !isDynamic {
		return defaultSMSSender.Check(ctx, phoneE164, code, schemeName)
	}
	p, err := NormalizeSMSProvider(provider)
	if provider == "" || err != nil {
		// Legacy flows (pre-multi-provider) were only ever sent via Aliyun PNVS:
		// pin to PNVS so admin switching provider mid-flow never breaks outstanding codes.
		return smsSenderForProvider(SMSProviderAliyunPNVS).Check(ctx, phoneE164, code, schemeName)
	}
	return smsSenderForProvider(p).Check(ctx, phoneE164, code, schemeName)
}

// ActiveSMSProviderForNewSend returns the normalized configured provider for new sends.
func ActiveSMSProviderForNewSend() string {
	p, err := NormalizeSMSProvider(ResolveAuthCredentials().SMSProvider)
	if err != nil {
		return SMSProviderAliyunPNVS
	}
	return p
}

func SandboxSMSDebugCode(phoneE164, schemeName string) string {
	return localSandboxSMS.DebugCode(phoneE164, schemeName)
}

// SetSMSSenderForTest overrides the SMS provider for tests; pass nil to restore dynamic runtime provider.
func SetSMSSenderForTest(s SMSSender) {
	if s == nil {
		defaultSMSSender = dynamicSMSSender{}
		return
	}
	defaultSMSSender = s
}

func currentSMSSender(ctx context.Context) SMSSender {
	if IsAuthSandboxContext(ctx) {
		return localSandboxSMS
	}
	return defaultSMSSender
}

// ─────────────────────────────────────────────────────────────────────────────
// Human Verification (Aliyun Captcha 2.0 + PoW controlled fallback)
// ─────────────────────────────────────────────────────────────────────────────

type CaptchaVerifier interface {
	VerifyIntelligentCaptcha(ctx context.Context, captchaVerifyParam, sceneID string) (pass bool, verifyCode string, certifyID string, err error)
}

type aliyunCaptchaClient struct {
	cred     aliyunCredentials
	endpoint string
}

func newAliyunCaptchaClientFromResolved(r *ResolvedAuthCredentials) *aliyunCaptchaClient {
	endpoint := r.CaptchaEndpoint
	if endpoint == "" {
		endpoint = "captcha.cn-shanghai.aliyuncs.com"
	}
	return &aliyunCaptchaClient{
		cred: aliyunCredentials{
			AccessKeyID:     r.CaptchaAccessKeyID,
			AccessKeySecret: r.CaptchaAccessKeySecret,
		},
		endpoint: endpoint,
	}
}

func (c *aliyunCaptchaClient) VerifyIntelligentCaptcha(ctx context.Context, captchaVerifyParam, sceneID string) (bool, string, string, error) {
	if !c.cred.valid() {
		return false, "", "", errors.New("aliyun captcha credentials missing")
	}
	if strings.TrimSpace(captchaVerifyParam) == "" {
		return false, "F002", "", nil
	}
	// Official HTTPS endpoint: POST / with application/x-www-form-urlencoded body.
	params := map[string]string{"CaptchaVerifyParam": captchaVerifyParam}
	if sceneID != "" {
		params["SceneId"] = sceneID
	}
	raw, status, err := aliyunSignedRequest(ctx, http.MethodPost, c.endpoint, params, false, "2023-03-05", "VerifyIntelligentCaptcha", c.cred, 3*time.Second)
	if err != nil {
		return false, "", "", err
	}
	var out struct {
		Code    string `json:"Code"`
		Success bool   `json:"Success"`
		Result  struct {
			VerifyResult bool   `json:"VerifyResult"`
			VerifyCode   string `json:"VerifyCode"`
			CertifyID    string `json:"CertifyID"`
		} `json:"Result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, "", "", fmt.Errorf("captcha decode error status=%d", status)
	}
	if status != http.StatusOK || !out.Success {
		return false, out.Code, "", errors.New("captcha api error")
	}
	return out.Result.VerifyResult && out.Result.VerifyCode == "T001", out.Result.VerifyCode, out.Result.CertifyID, nil
}

type dynamicCaptchaVerifier struct{}

func (dynamicCaptchaVerifier) VerifyIntelligentCaptcha(ctx context.Context, param, sceneID string) (bool, string, string, error) {
	return newAliyunCaptchaClientFromResolved(ResolveAuthCredentials()).VerifyIntelligentCaptcha(ctx, param, sceneID)
}

var defaultCaptchaVerifier CaptchaVerifier = dynamicCaptchaVerifier{}

func SetCaptchaVerifierForTest(v CaptchaVerifier) {
	if v == nil {
		defaultCaptchaVerifier = dynamicCaptchaVerifier{}
		return
	}
	defaultCaptchaVerifier = v
}

func commonSafeLog(format string, args ...any) {
	common.SysError(fmt.Sprintf(format, args...))
}

var adminTestFactoryOverride func() SMSSender = nil

var adminTestPNVSFactory = func() SMSSender {
	return newPNVSSenderFromResolved(ResolveAuthCredentials())
}

// SetAdminTestPNVSFactoryForTest overrides only the admin test-SMS sender factory.
func SetAdminTestPNVSFactoryForTest(f func() SMSSender) {
	adminTestFactoryOverride = f
	if f == nil {
		adminTestPNVSFactory = func() SMSSender { return newPNVSSenderFromResolved(ResolveAuthCredentials()) }
		return
	}
	adminTestPNVSFactory = f
}

// NewPNVSSenderForAdminTest builds a real PNVS sender from resolved credentials for
// admin credential connectivity checks (never uses sandbox sender).
func NewPNVSSenderForAdminTest() SMSSender {
	return adminTestPNVSFactory()
}

// SendSMSViaProvider sends an SMS verification code using a specific provider
// (sandbox context always uses local sandbox sender and never calls real providers).
func SendSMSViaProvider(ctx context.Context, provider, phoneE164, schemeName string) error {
	if IsAuthSandboxContext(ctx) {
		return localSandboxSMS.Send(ctx, SMSVerifySendInput{PhoneE164: phoneE164, SchemeName: schemeName})
	}
	if _, isDynamic := defaultSMSSender.(dynamicSMSSender); !isDynamic {
		return defaultSMSSender.Send(ctx, SMSVerifySendInput{PhoneE164: phoneE164, SchemeName: schemeName})
	}
	p, err := NormalizeSMSProvider(provider)
	if err != nil {
		p = SMSProviderAliyunPNVS
	}
	return smsSenderForProvider(p).Send(ctx, SMSVerifySendInput{PhoneE164: phoneE164, SchemeName: schemeName})
}

// ActiveSMSProviderLabelForAdmin returns a human label for the current provider.
func SMSProviderLabel(provider string) string {
	p, err := NormalizeSMSProvider(provider)
	if err != nil {
		p = SMSProviderAliyunPNVS
	}
	if p == SMSProviderVolc {
		return "Volcengine SMS"
	}
	return "Aliyun PNVS"
}

// NewSenderForAdminTestByProvider builds a real (non-sandbox) sender for the requested
// provider. When provider == "", uses the configured default SMS provider.
// Preserves SetAdminTestPNVSFactoryForTest hook when non-nil for existing unit tests.
func NewSenderForAdminTestByProvider(provider string) SMSSender {
	if adminTestFactoryOverride != nil {
		return adminTestFactoryOverride()
	}
	p := provider
	if strings.TrimSpace(p) == "" {
		p = ActiveSMSProviderForNewSend()
	}
	pn, err := NormalizeSMSProvider(p)
	if err != nil {
		pn = SMSProviderAliyunPNVS
	}
	return smsSenderForProvider(pn)
}
