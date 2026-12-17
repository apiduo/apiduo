package controller

import (
	"testing"

	/* APIDUO:coding-surface:BEGIN */
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	/* APIDUO:coding-surface:END */
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
)

func TestPaymentReturnPathUsesDefaultDashboardRoutes(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://dashboard.example.com/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	assert.Equal(
		t,
		"https://dashboard.example.com/wallet?pay=success",
		paymentReturnPath("/wallet?pay=success"),
	)
	assert.Equal(
		t,
		"https://dashboard.example.com/usage-logs",
		paymentReturnPath("/usage-logs"),
	)
}

/* APIDUO:coding-surface:BEGIN */
func TestPaymentReturnPathUsesCodingConsoleForCodingSurface(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://coding.example.com/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })
	t.Setenv(common.ApiduoSurfaceEnv, common.SurfaceCoding)

	assert.Equal(
		t,
		"https://coding.example.com/console?pay=success",
		paymentReturnPath("/wallet?pay=success"),
	)
	assert.Equal(
		t,
		"https://coding.example.com/console?pay=fail",
		paymentReturnPath("/coding-plan/console?pay=fail"),
	)
	assert.Equal(
		t,
		"https://coding.example.com/usage-logs",
		paymentReturnPath("/usage-logs"),
	)

	codingPlan := &model.SubscriptionPlan{CodingEnabled: true}
	assert.Equal(
		t,
		"https://coding.example.com/console?pay=success",
		subscriptionReturnPathForPlan(codingPlan, "success"),
	)
	assert.Equal(
		t,
		"https://coding.example.com/console?pay=fail",
		subscriptionReturnPathForPlan(nil, "fail"),
	)
}

/* APIDUO:coding-surface:END */
