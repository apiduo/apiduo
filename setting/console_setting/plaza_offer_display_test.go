package console_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
)

func TestGetPlazaHideOfferDisplay(t *testing.T) {
	previous := common.OptionMap
	t.Cleanup(func() { common.OptionMap = previous })

	cases := []struct {
		name string
		raw  string
		set  bool
		want bool
	}{
		{name: "missing row keeps default", set: false, want: false},
		{name: "true", raw: "true", set: true, want: true},
		{name: "surrounding spaces still true", raw: " true ", set: true, want: true},
		{name: "false", raw: "false", set: true, want: false},
		{name: "garbage", raw: "yes", set: true, want: false},
	}
	for _, tc := range cases {
		common.OptionMap = map[string]string{}
		if tc.set {
			common.OptionMap[PlazaHideOfferDisplayOptionKey] = tc.raw
		}
		if got := GetPlazaHideOfferDisplay(); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
