package controller

import (
	/* APIDUO:coding-surface:BEGIN */
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	/* APIDUO:coding-surface:END */)

/* APIDUO:coding-surface:BEGIN */
func returnPathTestContext(host string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "https://"+host+"/", nil)
	c.Request.Host = host
	return c
}

/* APIDUO:coding-surface:END */

func TestPaymentReturnPathUsesDefaultDashboardRoutes(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://dashboard.example.com/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	assert.Equal(
		t,
		"https://dashboard.example.com/wallet?pay=success",
		/* APIDUO:coding-domain:BEGIN */
		paymentReturnPath(nil, "/wallet?pay=success"),
		/* APIDUO:coding-domain:END */
	)
	assert.Equal(
		t,
		"https://dashboard.example.com/usage-logs",
		/* APIDUO:coding-domain:BEGIN */
		paymentReturnPath(nil, "/usage-logs"),
		/* APIDUO:coding-domain:END */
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
		paymentReturnPath(nil, "/wallet?pay=success"),
	)
	assert.Equal(
		t,
		"https://coding.example.com/console?pay=fail",
		paymentReturnPath(nil, "/coding-plan/console?pay=fail"),
	)
	assert.Equal(
		t,
		"https://coding.example.com/usage-logs",
		paymentReturnPath(nil, "/usage-logs"),
	)

	codingPlan := &model.SubscriptionPlan{CodingEnabled: true}
	assert.Equal(
		t,
		"https://coding.example.com/console?pay=success",
		subscriptionReturnPathForPlan(nil, codingPlan, "success"),
	)
	assert.Equal(
		t,
		"https://coding.example.com/console?pay=fail",
		subscriptionReturnPathForPlan(nil, nil, "fail"),
	)
}

func TestPaymentReturnPathUsesCodingHostAndOriginForDualHostInstance(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	previousCustomCallback := operation_setting.CustomCallbackAddress
	system_setting.ServerAddress = "https://main.example.com"
	operation_setting.CustomCallbackAddress = ""
	t.Cleanup(func() {
		system_setting.ServerAddress = previousAddress
		operation_setting.CustomCallbackAddress = previousCustomCallback
	})
	t.Setenv(common.ApiduoSurfaceEnv, common.SurfaceFull)
	t.Setenv(common.ApiduoCodingHostsEnv, "coding.example.com")
	t.Setenv(common.ApiduoCodingPublicOriginEnv, "https://coding.example.com/")

	codingCtx := returnPathTestContext("coding.example.com")
	mainCtx := returnPathTestContext("main.example.com")
	unknownCtx := returnPathTestContext("evil.example.com")
	codingPlan := &model.SubscriptionPlan{CodingEnabled: true}
	standardPlan := &model.SubscriptionPlan{}

	// Coding host: wallet / coding workspace return paths collapse onto the coding console,
	// and callback URLs stay on the coding origin.
	assert.Equal(t, "https://coding.example.com/console?pay=success", paymentReturnPath(codingCtx, "/wallet?pay=success"))
	assert.Equal(t, "https://coding.example.com/console?pay=fail", paymentReturnPath(codingCtx, "/coding-plan/console?pay=fail"))
	assert.Equal(t, "https://coding.example.com/usage-logs", paymentReturnPath(codingCtx, "/usage-logs"))
	assert.Equal(t, "https://coding.example.com", paymentCallbackBaseForRequest(codingCtx))
	assert.Equal(t, "https://coding.example.com/console?pay=success", subscriptionReturnPathForPlan(codingCtx, codingPlan, "success"))
	assert.Equal(t, "https://coding.example.com/console?pay=fail", subscriptionReturnPathForPlan(codingCtx, standardPlan, "fail"))
	assert.Equal(t, "https://coding.example.com/console?pay=pending", subscriptionOrderReturnPath(codingCtx, "", "pending"))

	// Main host: unchanged full-surface behavior on ServerAddress.
	assert.Equal(t, "https://main.example.com/wallet?pay=success", paymentReturnPath(mainCtx, "/wallet?pay=success"))
	assert.Equal(t, "https://main.example.com/coding-plan/console?pay=fail", paymentReturnPath(mainCtx, "/coding-plan/console?pay=fail"))
	assert.Equal(t, "https://main.example.com", paymentCallbackBaseForRequest(mainCtx))
	assert.Equal(t, "https://main.example.com/coding-plan/console?pay=success", subscriptionReturnPathForPlan(mainCtx, codingPlan, "success"))
	assert.Equal(t, "https://main.example.com/wallet?pay=fail", subscriptionReturnPathForPlan(mainCtx, standardPlan, "fail"))

	// Unknown host never becomes coding: no Host-header steering of return URLs.
	assert.Equal(t, "https://main.example.com/wallet?pay=success", paymentReturnPath(unknownCtx, "/wallet?pay=success"))
	assert.Equal(t, "https://main.example.com", paymentCallbackBaseForRequest(unknownCtx))

	// A custom callback address keeps applying only to full-surface requests.
	operation_setting.CustomCallbackAddress = "https://callback.example.com/"
	require.Equal(t, "https://callback.example.com/", paymentCallbackBaseForRequest(mainCtx))
	assert.Equal(t, "https://coding.example.com", paymentCallbackBaseForRequest(codingCtx))
}

/* APIDUO:coding-surface:END */
