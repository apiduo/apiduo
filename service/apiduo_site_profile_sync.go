package service

import (
	"context"

	"github.com/QuantumNous/new-api/model"
)

const syncTopicSiteProfiles = "site_profiles"

func init() {
	// Package init() runs before main() calls service.StartNodeSync().
	RegisterSyncTopic(syncTopicSiteProfiles, func(ctx context.Context) error {
		return model.ReloadSiteProfiles(ctx)
	})
}
