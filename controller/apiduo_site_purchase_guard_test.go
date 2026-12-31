package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEnforceSitePlanPaymentPolicyTwoWay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	prev := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prev })
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.DB.Create(&model.SiteProfile{
		SiteKey: "wb-site", Enabled: true, LockRevision: 1, LiveRevisionId: 1, LiveVersion: 1,
		DraftDoc: `{"site_key":"wb-site"}`,
	}).Error)
	rawDoc, err := json.Marshal(model.SiteProfileDoc{
		SchemaVersion: 1, SiteKey: "wb-site", Hosts: []string{"wb.example.com"},
		PublicOrigin: "https://wb.example.com", PlanIDs: []int{70},
	})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.SiteProfileRevision{
		Id: 1, SiteId: 1, Version: 1, Doc: string(rawDoc), ContentHash: "h1",
	}).Error)
	require.NoError(t, model.ReloadSiteProfiles(context.Background()))

	mkCtx := func(host, path string) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Host = host
		c.Request = req
		return c
	}

	// On independent site host: own plan allowed
	allow := false
	assert.False(t, enforceSitePlanPaymentPolicy(mkCtx("wb.example.com", "/api/subscription/epay/pay"),
		&model.SubscriptionPlan{SiteKey: "wb-site", AllowBalancePay: &allow}))

	// On independent site host: main plan (site_key="") rejected
	assert.True(t, enforceSitePlanPaymentPolicy(mkCtx("wb.example.com", "/api/subscription/epay/pay"),
		&model.SubscriptionPlan{SiteKey: ""}))

	// On independent site host: another site's plan rejected
	assert.True(t, enforceSitePlanPaymentPolicy(mkCtx("wb.example.com", "/api/subscription/epay/pay"),
		&model.SubscriptionPlan{SiteKey: "other"}))

	// On main host: main plan allowed, site plan rejected
	assert.False(t, enforceSitePlanPaymentPolicy(mkCtx("main.example.com", "/api/subscription/epay/pay"),
		&model.SubscriptionPlan{SiteKey: ""}))
	assert.True(t, enforceSitePlanPaymentPolicy(mkCtx("main.example.com", "/api/subscription/epay/pay"),
		&model.SubscriptionPlan{SiteKey: "wb-site"}))

	// Balance pay rejected when disabled
	assert.True(t, enforceSitePlanPaymentPolicy(mkCtx("wb.example.com", "/api/subscription/balance/pay"),
		&model.SubscriptionPlan{SiteKey: "wb-site", AllowBalancePay: &allow}))
}
