package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 支付设置页整表单走批量保存接口，提交的每个键都必须在可写清单（OptionMap / 扩展键）里，
// 否则批量接口会整批拒绝「Unknown option key」，设置页将完全无法保存。
func TestPaymentSettingsKeysWritableThroughBatchAPI(t *testing.T) {
	previous := common.OptionMap
	t.Cleanup(func() { common.OptionMap = previous })
	InitOptionMap()
	keys := []string{
		"PayAddress", "EpayId", "EpayKey", "Price", "MinTopUp", "CustomCallbackAddress", "PayMethods",
		"payment_setting.amount_options", "payment_setting.amount_discount",
		"payment_setting.epay_sign_type", "payment_setting.epay_merchant_private_key", "payment_setting.epay_platform_public_key",
		"payment_setting.alipay_app_id", "payment_setting.alipay_private_key", "payment_setting.alipay_public_key",
		"payment_setting.wechatpay_app_id", "payment_setting.wechatpay_mch_id", "payment_setting.wechatpay_api_v3_secret",
		"payment_setting.wechatpay_private_key", "payment_setting.wechatpay_serial_no",
		"payment_setting.wechatpay_public_key", "payment_setting.wechatpay_public_key_id",
		"StripeApiSecret", "StripeWebhookSecret", "StripePriceId", "StripeUnitPrice", "StripeMinTopUp", "StripePromotionCodesEnabled",
		"CreemApiKey", "CreemWebhookSecret", "CreemTestMode", "CreemProducts",
		"WaffoEnabled", "WaffoSandbox", "WaffoMerchantId", "WaffoCurrency", "WaffoUnitPrice", "WaffoMinTopUp",
		"WaffoNotifyUrl", "WaffoReturnUrl", "WaffoPublicCert", "WaffoSandboxPublicCert",
		"WaffoApiKey", "WaffoPrivateKey", "WaffoSandboxApiKey", "WaffoSandboxPrivateKey", "WaffoPayMethods",
	}
	for _, key := range keys {
		require.True(t, OptionKeyWritable(key), "批量保存接口必须可写支付设置键：%s", key)
	}
	_, registered := common.OptionMap["payment_setting.alipay_app_id"]
	assert.True(t, registered, "payment_setting 配置应默认导出到 OptionMap")
}
