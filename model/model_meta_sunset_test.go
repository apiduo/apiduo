package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateCatalogFieldsSunsetDate(t *testing.T) {
	cases := []struct {
		name    string
		release string
		sunset  string
		wantErr string
	}{
		{name: "empty sunset is allowed", release: "2026-01-01", sunset: ""},
		{name: "valid sunset without release", sunset: "2026-12-31"},
		{name: "valid sunset after release", release: "2026-01-01", sunset: "2026-06-01"},
		{name: "malformed date", sunset: "2026/12/31", wantErr: "sunset_date must be a valid date in YYYY-MM-DD format"},
		{name: "non padded date", sunset: "2026-1-5", wantErr: "sunset_date must be a valid date in YYYY-MM-DD format"},
		{name: "impossible month", sunset: "2026-13-01", wantErr: "sunset_date must be a valid date in YYYY-MM-DD format"},
		{name: "sunset equals release", release: "2026-01-01", sunset: "2026-01-01", wantErr: "sunset_date must be after release_date"},
		{name: "sunset before release", release: "2026-06-01", sunset: "2026-01-01", wantErr: "sunset_date must be after release_date"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mi := &Model{ModelName: "demo", ReleaseDate: tc.release, SunsetDate: tc.sunset}
			err := validateCatalogFields(mi)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tc.wantErr, err.Error())
		})
	}
}

func TestModelCatalogExposesSunsetDate(t *testing.T) {
	db := setupModelCatalogDB(t)
	// Use dates relative to today so the test never crosses into lifecycle.StateRetired on wall-clock rollover.
	day := time.Now().UTC().Truncate(24 * time.Hour)
	releaseDate := day.AddDate(0, -6, 0).Format("2006-01-02")
	sunsetDate := day.AddDate(0, 6, 0).Format("2006-01-02")
	require.NoError(t, db.Create(&Channel{
		Id:     1,
		Type:   1,
		Name:   "primary",
		Models: "retiring-model",
		Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&Ability{
		Group: "default", Model: "retiring-model", ChannelId: 1, Enabled: true,
	}).Error)
	require.NoError(t, db.Create(&Model{
		ModelName:   "retiring-model",
		NameRule:    NameRuleExact,
		Status:      1,
		ReleaseDate: releaseDate,
		SunsetDate:  sunsetDate,
	}).Error)

	catalog, err := GetModelCatalog()
	require.NoError(t, err)
	entry := findCatalogEntry(catalog, "retiring-model")
	require.NotNil(t, entry)
	assert.Equal(t, sunsetDate, entry.SunsetDate)
	assert.Equal(t, releaseDate, entry.ReleaseDate)
}

func TestModelPatchSunsetDate(t *testing.T) {
	setupModelMetaGuardDB(t)
	require.NoError(t, DB.Create(&Model{
		ModelName: "demo", NameRule: NameRuleExact, Status: 1, ReleaseDate: "2026-01-01",
	}).Error)
	var mi Model
	require.NoError(t, DB.Where("model_name = ?", "demo").First(&mi).Error)

	require.NoError(t, mi.Patch(map[string]any{"sunset_date": "2026-06-30"}))
	assert.Equal(t, "2026-06-30", mi.SunsetDate)

	require.NoError(t, mi.Patch(map[string]any{"sunset_date": ""}))
	assert.Empty(t, mi.SunsetDate)
}
