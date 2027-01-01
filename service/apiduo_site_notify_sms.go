package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// sendSiteSmsNotify sends a non-verification notification SMS using a site's resolved credentials
// and template variable mapping. Supported providers: volc (SendSms) and aliyun (SendSms).
// Endpoint override is only used in tests (httptest server).
var siteNotifySmsEndpointOverride string

type siteNotifyVars struct {
	SiteName   string
	PoolName   string
	Credits    string
	Days       string
	ExpireDate string
	Scene      string // "expiry" or "low_balance"
}

// buildTemplateParams maps semantic vars via the site's mapping map.
// If mapping is empty, default semantic keys (days/credits/expire_date/pool_name/site_name) are used directly.
func buildTemplateParams(vars siteNotifyVars, mapping map[string]string) string {
	semantic := map[string]string{
		"days":       vars.Days,
		"credits":    vars.Credits,
		"expire_date": vars.ExpireDate,
		"pool_name":  vars.PoolName,
		"site_name":  vars.SiteName,
	}
	out := map[string]string{}
	if len(mapping) == 0 {
		// Default mapping sends only the non-empty subset that typical templates use:
		// include all five (cloud API ignores extra unused keys or user provides explicit mapping).
		for k, v := range semantic {
			out[k] = v
		}
	} else {
		for semKey, paramName := range mapping {
			semKey = strings.TrimSpace(semKey)
			paramName = strings.TrimSpace(paramName)
			if semKey == "" || paramName == "" {
				continue
			}
			if val, ok := semantic[semKey]; ok {
				out[paramName] = val
			}
		}
	}
	if len(out) == 0 {
		return ""
	}
	b, _ := common.Marshal(out)
	return string(b)
}

func normalizeNotifyPhone(phoneE164 string, provider string) string {
	p := strings.TrimSpace(phoneE164)
	if provider == "volc" {
		// Volc accepts 188... or +86188...; strip +86 prefix for mainland numbers to match account convention
		if strings.HasPrefix(p, "+86") && len(p) == 14 {
			return p[3:]
		}
		return p
	}
	// Aliyun SendSms accepts +86... or 188...
	return p
}

func sendSiteSmsNotify(ctx context.Context, cred *model.ResolvedSiteSMSCredentials, templateID string, paramsJSON string, phoneE164 string) error {
	if cred == nil || !cred.ValidForNotify() {
		return errors.New("sms credentials incomplete")
	}
	templateID = strings.TrimSpace(templateID)
	if templateID == "" {
		return errors.New("template_id is empty")
	}
	phone := normalizeNotifyPhone(phoneE164, cred.Provider)
	if phone == "" {
		return errors.New("empty phone number")
	}

	switch cred.Provider {
	case "volc":
		endpoint := strings.TrimSpace(cred.Endpoint)
		if siteNotifySmsEndpointOverride != "" {
			endpoint = siteNotifySmsEndpointOverride
		}
		if endpoint == "" {
			endpoint = "sms.volcengineapi.com"
		}
		// volcCallAPI prepends https://; strip protocol if override uses http:// for local httptest
		vEndpoint := strings.TrimPrefix(strings.TrimPrefix(endpoint, "https://"), "http://")
		body := map[string]any{
			"SmsAccount":    cred.SmsAccount,
			"Sign":          cred.SignName,
			"TemplateID":    templateID,
			"PhoneNumbers":  phone,
		}
		if paramsJSON != "" {
			body["TemplateParam"] = paramsJSON
		}

		raw, status, err := volcCallAPI(ctx, volcCredentials{AccessKeyID: cred.AccessKeyID, AccessKeySecret: cred.AccessKeySec}, vEndpoint, "SendSms", body)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return fmt.Errorf("volc SendSms HTTP %d", status)
		}
		if meta, mErr := volcParseResponseMeta(raw); mErr == nil && meta != nil {
			return fmt.Errorf("volc SendSms failed (%s: %s)", meta.Code, meta.Message)
		}
		var resp struct {
			Result json.RawMessage `json:"Result"`
		}
		_ = common.Unmarshal(raw, &resp)
		var resObj struct {
			MessageID json.RawMessage `json:"MessageID"`
		}
		if len(resp.Result) > 0 && json.Unmarshal(resp.Result, &resObj) == nil && len(resObj.MessageID) > 0 {
			return nil
		}
		return errors.New("volc SendSms returned empty MessageID")

	case "aliyun":
		endpoint := strings.TrimSpace(cred.Endpoint)
		if siteNotifySmsEndpointOverride != "" {
			endpoint = strings.TrimPrefix(strings.TrimPrefix(siteNotifySmsEndpointOverride, "http://"), "https://")
		}
		if endpoint == "" {
			endpoint = "dysmsapi.aliyuncs.com"
		}
		params := map[string]string{
			"PhoneNumbers": phone,
			"SignName":     cred.SignName,
			"TemplateCode": templateID,
			"RegionId":     "cn-hangzhou",
		}
		if paramsJSON != "" {
			params["TemplateParam"] = paramsJSON
		}

		raw, _, err := aliyunSignedRequest(ctx, http.MethodPost, endpoint, params, true, "2017-05-25", "SendSms", aliyunCredentials{AccessKeyID: cred.AccessKeyID, AccessKeySecret: cred.AccessKeySec}, 6*time.Second)
		if err != nil {
			return err
		}
		var out struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		}
		_ = common.Unmarshal(raw, &out)
		if out.Code != "OK" {
			return fmt.Errorf("aliyun SendSms failed (%s: %s)", out.Code, out.Message)
		}
		return nil
	default:
		return fmt.Errorf("unsupported sms provider %q", cred.Provider)
	}
}

// lookupUserPhoneE164 retrieves a user's verified mobile number from encrypted user_identities (never plaintext in logs).
func lookupUserPhoneE164(userId int) (string, bool) {
	row, err := model.GetUserMobileIdentity(userId)
	if err != nil || row == nil {
		return "", false
	}
	phone, err := model.IdentityPhoneE164(row)
	if err != nil || phone == "" {
		return "", false
	}
	return phone, true
}

// Helper accessors exposed to controller for SMS capabilities, preview and test sends.
func SiteSMSCapabilities() map[string]any {
	c, _ := model.ResolveSiteSMSCredentials(&model.SiteNotifyConfig{SMSProvider: "inherit", AllowSMS: true, ExpiryTemplateID: "probe"})
	out := map[string]any{
		"supported_providers": []string{"inherit", "volc", "aliyun"},
		"default_api":         "volc: SendSms / aliyun: SendSms (normal notification SMS, not verify-code)",
		"inheritable_ready":   c != nil && c.ValidForNotify(),
	}
	if c != nil {
		out["inheritable_provider"] = c.Provider
		out["inheritable_sign"] = c.SignName
	}
	return out
}

func SiteNotifyVariableDictionary() map[string]string {
	return map[string]string{
		"days":        "整数天数（剩余可用天数或距离到期的天数，如 \"7\"）",
		"credits":     "剩余积分数量（按池 Q 换算后的纯数字，如 \"5200\"）",
		"expire_date": "到期日期 YYYY-MM-DD",
		"pool_name":   "池类型名称（月付池 / 年付池 / 加量包池）",
		"site_name":   "站点品牌名称（SiteProfile brand.site_name）",
	}
}

type SiteNotifyPreviewVarsInput struct {
	SiteKey string
	PoolKind string
	Days     int
	Credits  string
	Scene    string
}

func BuildSiteNotifyPreviewParams(in SiteNotifyPreviewVarsInput, mapping map[string]string) string {
	days := in.Days
	if days <= 0 {
		if in.Scene == "low_balance" {
			days = 365
		} else {
			days = 7
		}
	}
	credits := in.Credits
	if credits == "" {
		credits = "5000"
	}
	siteName := in.SiteKey
	if doc := model.FindPublishedSiteByKey(in.SiteKey); doc != nil && doc.Brand.SiteName != "" {
		siteName = doc.Brand.SiteName
	}
	poolName := sitePoolKindLabelZh(in.PoolKind)
	vars := siteNotifyVars{
		SiteName: siteName, PoolName: poolName, Credits: credits,
		Days: fmt.Sprintf("%d", days), ExpireDate: time.Now().Add(time.Duration(days)*24*time.Hour).Format("2006-01-02"),
		Scene: in.Scene,
	}
	return buildTemplateParams(vars, mapping)
}

func SendSiteNotifyTestSMS(ctx context.Context, cred *model.ResolvedSiteSMSCredentials, templateID, paramsJSON, phone string) error {
	return sendSiteSmsNotify(ctx, cred, templateID, paramsJSON, phone)
}

func LookupBoundUserPhoneForAdmin(userId int) string {
	p, _ := lookupUserPhoneE164(userId)
	return p
}

