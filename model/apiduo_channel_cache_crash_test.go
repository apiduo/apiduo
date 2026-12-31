package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// Reproduces the production crash: FixAbility truncates and re-inserts abilities in
// chunks while SyncChannelCache concurrently reads all channels. A channel whose
// group is not yet re-inserted into abilities must never panic InitChannelCache.
func TestInitChannelCacheSurvivesPartialAbilitiesRebuild(t *testing.T) {
	prevCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	defer func() { common.MemoryCacheEnabled = prevCache }()

	// Arrange sqlite test DB (DB is initialized by model TestMain / Test setup).
	require.NotNil(t, DB)
	require.NoError(t, DB.AutoMigrate(&Channel{}, &Ability{}))
	prevChans, prevAbils := []*Channel{}, []*Ability{}
	DB.Find(&prevChans)
	DB.Find(&prevAbils)
	t.Cleanup(func() {
		DB.Exec("DELETE FROM channels")
		DB.Exec("DELETE FROM abilities")
		for _, c := range prevChans {
			DB.Create(c)
		}
		for _, a := range prevAbils {
			DB.Create(a)
		}
		InitChannelCache()
	})

	DB.Exec("DELETE FROM channels")
	DB.Exec("DELETE FROM abilities")
	// Channel has groups default,vip but abilities ONLY has default (mid-TRUNCATE rebuild state).
	require.NoError(t, DB.Create(&Channel{
		Name: "partial-group-ch", Type: 1, Key: "sk-test-key-1234567890",
		Status: common.ChannelStatusEnabled, Group: "default,vip", Models: "m-crash-test",
	}).Error)
	require.NoError(t, DB.Create(&Ability{Group: "default", Model: "m-crash-test", ChannelId: 1, Enabled: true}).Error)

	require.NotPanics(t, func() {
		InitChannelCache()
	}, "InitChannelCache must never panic on missing group inner map")
}
