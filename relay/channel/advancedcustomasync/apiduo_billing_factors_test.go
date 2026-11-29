// APIDUO:billing-factors:BEGIN
package advancedcustomasync

import (
	"testing"

	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
)

// resolutionFactor is the shape an operator writes to price 1080P above 720P.
func resolutionFactor() kitdto.AdvancedAsyncBillingFactor {
	return kitdto.AdvancedAsyncBillingFactor{
		Key:    "resolution",
		Path:   []string{"resolution"},
		Values: map[string]float64{"720P": 1, "1080P": 4.0 / 3.0},
	}
}

func TestEstimateBillingMultipliesResolutionFactor(t *testing.T) {
	config := testConfig()
	config.Billing = kitdto.AdvancedAsyncBilling{
		Factors: []kitdto.AdvancedAsyncBillingFactor{resolutionFactor()},
	}
	adaptor := testAdaptor(t, config)
	adaptor.submitBody = []byte(`{"model":"happyhorse11","duration":5,"resolution":"1080P"}`)

	ratios := adaptor.EstimateBilling(nil, nil)
	if len(ratios) != 1 {
		t.Fatalf("ratios = %v, want only the resolution factor", ratios)
	}
	if got := ratios["resolution"]; got != 4.0/3.0 {
		t.Fatalf("resolution ratio = %v, want 4/3", got)
	}
}

func TestEstimateBillingDropsFactorAtBaseTier(t *testing.T) {
	config := testConfig()
	config.Billing = kitdto.AdvancedAsyncBilling{
		Factors: []kitdto.AdvancedAsyncBillingFactor{resolutionFactor()},
	}
	adaptor := testAdaptor(t, config)
	adaptor.submitBody = []byte(`{"model":"happyhorse11","duration":5,"resolution":"720P"}`)

	ratios := adaptor.EstimateBilling(nil, nil)
	if _, present := ratios["resolution"]; present {
		t.Fatalf("a factor of 1 must not add a ratio: %v", ratios)
	}
}

func TestEstimateBillingFactorIgnoresCase(t *testing.T) {
	config := testConfig()
	config.Billing = kitdto.AdvancedAsyncBilling{
		Factors: []kitdto.AdvancedAsyncBillingFactor{resolutionFactor()},
	}
	adaptor := testAdaptor(t, config)
	// Clients disagree on 1080P versus 1080p; both must price the same.
	adaptor.submitBody = []byte(`{"model":"happyhorse11","duration":5,"resolution":"1080p"}`)

	if got := adaptor.EstimateBilling(nil, nil)["resolution"]; got != 4.0/3.0 {
		t.Fatalf("resolution ratio = %v, want 4/3", got)
	}
}

func TestEstimateBillingFactorAbsentKeepsPrice(t *testing.T) {
	config := testConfig()
	config.Billing = kitdto.AdvancedAsyncBilling{
		Factors: []kitdto.AdvancedAsyncBillingFactor{resolutionFactor()},
	}
	adaptor := testAdaptor(t, config)
	adaptor.submitBody = []byte(`{"model":"happyhorse11","duration":5}`)

	if ratios := adaptor.EstimateBilling(nil, nil); ratios != nil {
		t.Fatalf("an unmatched factor must add no ratio: %v", ratios)
	}
}

func TestEstimateBillingFactorAppliesWithoutDuration(t *testing.T) {
	config := testConfig()
	config.Billing = kitdto.AdvancedAsyncBilling{
		Factors: []kitdto.AdvancedAsyncBillingFactor{resolutionFactor()},
	}
	adaptor := testAdaptor(t, config)
	adaptor.submitBody = []byte(`{"model":"happyhorse11","resolution":"1080P"}`)

	ratios := adaptor.EstimateBilling(nil, nil)
	if _, present := ratios["seconds"]; present {
		t.Fatalf("a channel never adds seconds to the ratio map: %v", ratios)
	}
	if got := ratios["resolution"]; got != 4.0/3.0 {
		t.Fatalf("resolution ratio = %v, want 4/3", got)
	}
}

func TestEstimateBillingRejectsMalformedFactor(t *testing.T) {
	for name, factor := range map[string]kitdto.AdvancedAsyncBillingFactor{
		"empty key":    {Path: []string{"resolution"}, Values: map[string]float64{"720P": 1}},
		"empty path":   {Key: "resolution", Values: map[string]float64{"720P": 1}},
		"empty values": {Key: "resolution", Path: []string{"resolution"}},
		"negative": {
			Key:    "resolution",
			Path:   []string{"resolution"},
			Values: map[string]float64{"720P": -1},
		},
	} {
		config := testConfig()
		config.Billing = kitdto.AdvancedAsyncBilling{Factors: []kitdto.AdvancedAsyncBillingFactor{factor}}
		if err := config.Validate(); err == nil {
			t.Fatalf("%s: expected a validation error", name)
		}
	}
}

// APIDUO:billing-factors:END
