package model

import "testing"

func TestPriceSnapshotFingerprintTracksPriceOnly(t *testing.T) {
	base := priceSnapshot{
		QuotaType:       0,
		ModelRatio:      0.5,
		CompletionRatio: 4,
		BillingExpr:     "",
	}
	if base.fingerprint() != base.fingerprint() {
		t.Fatal("the fingerprint must be deterministic")
	}

	// A different price is a different fingerprint; that is what appends a row.
	changed := base
	changed.ModelRatio = 0.4
	if base.fingerprint() == changed.fingerprint() {
		t.Fatal("a changed ratio must change the fingerprint")
	}

	// Moving from a ratio to a fixed call price is also a price change.
	fixed := base
	fixed.ModelPrice = 0.02
	if base.fingerprint() == fixed.fingerprint() {
		t.Fatal("a fixed call price must change the fingerprint")
	}

	// Cache ratio participates: a cheaper cache read is a real price change.
	cache := 0.25
	withCache := base
	withCache.CacheRatio = &cache
	if base.fingerprint() == withCache.fingerprint() {
		t.Fatal("a cache ratio must change the fingerprint")
	}
}

func TestPriceSnapshotComparablePrice(t *testing.T) {
	perCall := priceSnapshot{ModelPrice: 0.04, ModelRatio: 0}
	if got := perCall.comparablePrice(); got != 0.04 {
		t.Fatalf("per-call model should compare on its call price, got %v", got)
	}

	perToken := priceSnapshot{ModelRatio: 0.5}
	if got := perToken.comparablePrice(); got != 1 {
		t.Fatalf("token model should compare on ratio*2, got %v", got)
	}

	free := priceSnapshot{}
	if got := free.comparablePrice(); got != 0 {
		t.Fatalf("unpriced model must report zero, got %v", got)
	}

	// An expression has no single price: the charge depends on usage. A stale
	// ratio stored beside it must not make the model look comparable, or
	// switching a model to an expression would read as a 100% drop.
	expression := priceSnapshot{ModelRatio: 0.5, BillingExpr: `tier("base", u("seconds") * 0.02)`}
	if got := expression.comparablePrice(); got != 0 {
		t.Fatalf("expression-priced model must report zero, got %v", got)
	}
}

func TestIsPricingOptionKey(t *testing.T) {
	for _, key := range []string{
		"ModelRatio",
		"ModelPrice",
		"CompletionRatio",
		"GroupRatio",
		"billing_setting.billing_expr",
	} {
		if !IsPricingOptionKey(key) {
			t.Fatalf("%s changes prices and must be recorded", key)
		}
	}
	for _, key := range []string{
		"SystemName",
		"ModelRequestRateLimitGroup",
		"console_setting.faq",
	} {
		if IsPricingOptionKey(key) {
			t.Fatalf("%s does not change prices and must not append history", key)
		}
	}
}
