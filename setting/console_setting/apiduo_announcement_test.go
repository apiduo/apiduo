package console_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateLegacyAnnouncementsKeepsStoredBadFieldsMigratable(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })
	consoleSetting.Announcements = ""

	const legacy = `[{"id":1,"content":"  ","title":42,"type":false,"extra":[],"expiresAt":null,"updatedAt":{},"publishDate":"2026-07-20T00:00:00Z"}]`
	require.NoError(t, ValidateLegacyAnnouncements(legacy))
	assert.Error(t, ValidateConsoleSettings(legacy, "Announcements"), "new writes must still reject the bad fields")

	// Old rules that already rejected a value must keep rejecting it during migration.
	assert.Error(t, ValidateLegacyAnnouncements(`[{"content":"","publishDate":"2026-07-20T00:00:00Z"}]`))
	assert.Error(t, ValidateLegacyAnnouncements(`{invalid`))
}
