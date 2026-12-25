package console_setting

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// PlazaHideOfferDisplayOptionKey is the option row behind the plaza's
// "hide offer display" switch (registered on ConsoleSetting as
// plaza_hide_offer_display, written through /api/option/batch).
const PlazaHideOfferDisplayOptionKey = "console_setting.plaza_hide_offer_display"

// GetPlazaHideOfferDisplay reports whether the plaza hides offer tickets and
// struck-through base prices.
//
// Reads the option row under OptionMapRWMutex instead of the ConsoleSetting
// struct: a save writes the map entry and then mutates the struct by
// reflection while still holding that lock, so an unlocked struct read from a
// request goroutine would race with the save. The value is trimmed and parsed
// like the write-time validator does, so a row saved with surrounding spaces
// still means what validation accepted. A missing row means the shipped
// default (show offers).
func GetPlazaHideOfferDisplay() bool {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[PlazaHideOfferDisplayOptionKey]
	common.OptionMapRWMutex.RUnlock()
	value, err := strconv.ParseBool(strings.TrimSpace(raw))
	return err == nil && value
}
