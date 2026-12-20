package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Legacy Announcements option values could hold whitespace-only contents or
// non-string optional fields. Startup migration must copy them like before so
// one old row cannot drop the whole announcements array.
func TestMigrateRetiredFrontendOptionsKeepsLegacyAnnouncementBadFields(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	const legacy = `[{"content":"  ","title":42,"publishDate":"2026-07-20T00:00:00Z"}]`
	require.NoError(t, db.Create(&Option{Key: "Announcements", Value: legacy}).Error)

	require.NoError(t, MigrateRetiredFrontendOptions())
	assert.Equal(t, legacy, requireOptionValue(t, db, "console_setting.announcements"))
	requireOptionMissing(t, db, "Announcements")
}
