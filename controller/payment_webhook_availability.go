package controller

import (
	"strings"

	/* APIDUO:official-payment:BEGIN */
	"github.com/QuantumNous/new-api/model"
	/* APIDUO:official-payment:END */
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

func isPaymentComplianceConfirmed() bool {
	return operation_setting.IsPaymentComplianceConfirmed()
}

func isStripeTopUpEnabled() bool {
	if !isPaymentComplianceConfirmed() {
		return false
	}
	return strings.TrimSpace(setting.StripeApiSecret) != "" &&
		strings.TrimSpace(setting.StripeWebhookSecret) != "" &&
		strings.TrimSpace(setting.StripePriceId) != ""
}

func isStripeWebhookConfigured() bool {
	return strings.TrimSpace(setting.StripeWebhookSecret) != ""
}

func isStripeWebhookEnabled() bool {
	return isStripeTopUpEnabled()
}

func isCreemTopUpEnabled() bool {
	if !isPaymentComplianceConfirmed() {
		return false
	}
	products := strings.TrimSpace(setting.CreemProducts)
	return strings.TrimSpace(setting.CreemApiKey) != "" &&
		products != "" &&
		products != "[]"
}

func isCreemWebhookConfigured() bool {
	return strings.TrimSpace(setting.CreemWebhookSecret) != ""
}

func isCreemWebhookEnabled() bool {
	return isCreemTopUpEnabled() && isCreemWebhookConfigured()
}

func isWaffoTopUpEnabled() bool {
	if !isPaymentComplianceConfirmed() {
		return false
	}
	if !setting.WaffoEnabled {
		return false
	}

	return isWaffoWebhookConfigured()
}

func isWaffoWebhookConfigured() bool {
	if setting.WaffoSandbox {
		return strings.TrimSpace(setting.WaffoSandboxApiKey) != "" &&
			strings.TrimSpace(setting.WaffoSandboxPrivateKey) != "" &&
			strings.TrimSpace(setting.WaffoSandboxPublicCert) != ""
	}

	return strings.TrimSpace(setting.WaffoApiKey) != "" &&
		strings.TrimSpace(setting.WaffoPrivateKey) != "" &&
		strings.TrimSpace(setting.WaffoPublicCert) != ""
}

func isWaffoWebhookEnabled() bool {
	return isWaffoTopUpEnabled()
}

func isWaffoPancakeTopUpEnabled() bool {
	if !isPaymentComplianceConfirmed() {
		return false
	}
	// Presence-of-credentials = enabled. Webhook public keys ship inside
	// the SDK; mode (test/prod) is read from each event.
	return strings.TrimSpace(setting.WaffoPancakeMerchantID) != "" &&
		strings.TrimSpace(setting.WaffoPancakePrivateKey) != "" &&
		strings.TrimSpace(setting.WaffoPancakeProductID) != ""
}

func isWaffoPancakeWebhookConfigured() bool {
	return isWaffoPancakeTopUpEnabled()
}

func isWaffoPancakeWebhookEnabled() bool {
	return isWaffoPancakeTopUpEnabled()
}

func isEpayTopUpEnabled() bool {
	if !isPaymentComplianceConfirmed() {
		return false
	}
	return isEpayWebhookConfigured() && len(operation_setting.PayMethods) > 0
}

func isEpayWebhookConfigured() bool {
	if strings.TrimSpace(operation_setting.PayAddress) == "" || strings.TrimSpace(operation_setting.EpayId) == "" {
		return false
	}
	if paymentSetting := operation_setting.GetPaymentSetting(); paymentSetting.EpaySignType == operation_setting.EpaySignTypeRSA {
		return strings.TrimSpace(paymentSetting.EpayMerchantPrivateKey) != "" &&
			strings.TrimSpace(paymentSetting.EpayPlatformPublicKey) != ""
	}
	return strings.TrimSpace(operation_setting.EpayKey) != ""
}

func isEpayWebhookEnabled() bool {
	return isEpayTopUpEnabled()
}

/* APIDUO:official-payment:BEGIN */
// isAlipayOfficialTopUpEnabled reports whether the official Alipay gateway is
// fully configured. When enabled, the "alipay" payment button is routed to the
// official gateway instead of Epay.
func isAlipayOfficialTopUpEnabled() bool {
	if !isPaymentComplianceConfirmed() {
		return false
	}
	ps := operation_setting.GetPaymentSetting()
	return strings.TrimSpace(ps.AlipayAppId) != "" &&
		strings.TrimSpace(ps.AlipayPrivateKey) != "" &&
		strings.TrimSpace(ps.AlipayPublicKey) != ""
}

// isWechatOfficialTopUpEnabled reports whether WeChat Pay APIv3 is fully
// configured. When enabled, the "wxpay" payment button is routed to the
// official gateway instead of Epay.
func isWechatOfficialTopUpEnabled() bool {
	if !isPaymentComplianceConfirmed() {
		return false
	}
	ps := operation_setting.GetPaymentSetting()
	return strings.TrimSpace(ps.WechatPayAppId) != "" &&
		strings.TrimSpace(ps.WechatPayMchId) != "" &&
		len(strings.TrimSpace(ps.WechatPayApiV3Key)) == 32 &&
		strings.TrimSpace(ps.WechatPayPrivateKey) != "" &&
		strings.TrimSpace(ps.WechatPaySerialNo) != "" &&
		strings.TrimSpace(ps.WechatPayPublicKey) != "" &&
		strings.TrimSpace(ps.WechatPayPublicKeyId) != ""
}

// officialProviderForPaymentMethod returns the official payment provider that
// should handle the given visible payment method, or "" when Epay handles it.
func officialProviderForPaymentMethod(paymentMethod string) string {
	switch paymentMethod {
	case "alipay":
		if isAlipayOfficialTopUpEnabled() {
			return model.PaymentProviderAlipay
		}
	case "wxpay":
		if isWechatOfficialTopUpEnabled() {
			return model.PaymentProviderWechatPay
		}
	}
	return ""
}

/* APIDUO:official-payment:END */
