package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// ModelPriceHistory is one price fingerprint per model, appended only when the
// fingerprint changes.
//
// The plaza answers "should I buy now or wait": that needs a previous price and
// the moment it changed, not a full audit trail. Keeping one row per change
// (and at most priceHistoryKeep rows per model) is enough to show "↓30%, 6 days
// ago" without turning the options table into a time series.
type ModelPriceHistory struct {
	Id        int     `json:"id" gorm:"primaryKey"`
	ModelName string  `json:"model_name" gorm:"size:128;index:idx_price_history_lookup,priority:1"`
	PriceHash string  `json:"price_hash" gorm:"size:64"`
	// Comparable is the number the change percentage is computed from: the
	// per-request price when the model is priced per call, otherwise the input
	// price per million tokens. Zero means "not comparable" and suppresses the
	// percentage while keeping the timestamp.
	Comparable  float64 `json:"comparable"`
	Snapshot    string  `json:"snapshot" gorm:"type:text"`
	EffectiveAt int64   `json:"effective_at" gorm:"bigint;index:idx_price_history_lookup,priority:2"`
	CreatedAt   int64   `json:"created_at" gorm:"bigint"`
}

// priceHistoryKeep bounds the rows per model. Four is more than the UI reads
// (two) and enough to survive a burst of edits during a campaign.
const priceHistoryKeep = 4

// pricingOptionKeys are the options whose change can move a model's price.
// GroupRatio is included because every listed price is multiplied by it.
var pricingOptionKeys = map[string]struct{}{
	"ModelRatio":                 {},
	"ModelPrice":                 {},
	"CompletionRatio":            {},
	"CacheRatio":                 {},
	"CreateCacheRatio":           {},
	"ImageRatio":                 {},
	"AudioRatio":                 {},
	"AudioCompletionRatio":       {},
	"GroupRatio":                 {},
	"billing_setting.billing_mode": {},
	"billing_setting.billing_expr": {},
}

// IsPricingOptionKey reports whether saving this option can change a price.
func IsPricingOptionKey(key string) bool {
	if _, ok := pricingOptionKeys[key]; ok {
		return true
	}
	return strings.HasPrefix(key, "billing_setting.")
}

// priceSnapshot is the subset of a pricing row that decides what a caller pays.
// Description and tags change freely without being a price change.
type priceSnapshot struct {
	QuotaType       int      `json:"quota_type"`
	ModelRatio      float64  `json:"model_ratio"`
	ModelPrice      float64  `json:"model_price"`
	CompletionRatio float64  `json:"completion_ratio"`
	CacheRatio      *float64 `json:"cache_ratio,omitempty"`
	ImageRatio      *float64 `json:"image_ratio,omitempty"`
	BillingMode     string   `json:"billing_mode,omitempty"`
	BillingExpr     string   `json:"billing_expr,omitempty"`
}

func buildPriceSnapshot(pricing Pricing) priceSnapshot {
	return priceSnapshot{
		QuotaType:       pricing.QuotaType,
		ModelRatio:      pricing.ModelRatio,
		ModelPrice:      pricing.ModelPrice,
		CompletionRatio: pricing.CompletionRatio,
		CacheRatio:      pricing.CacheRatio,
		ImageRatio:      pricing.ImageRatio,
		BillingMode:     pricing.BillingMode,
		BillingExpr:     pricing.BillingExpr,
	}
}

func (snapshot priceSnapshot) fingerprint() string {
	payload := fmt.Sprintf(
		"%d|%.8f|%.8f|%.8f|%s",
		snapshot.QuotaType,
		snapshot.ModelRatio,
		snapshot.ModelPrice,
		snapshot.CompletionRatio,
		snapshot.BillingExpr,
	)
	if snapshot.CacheRatio != nil {
		payload += fmt.Sprintf("|c%.6f", *snapshot.CacheRatio)
	}
	if snapshot.ImageRatio != nil {
		payload += fmt.Sprintf("|i%.6f", *snapshot.ImageRatio)
	}
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// comparablePrice is the number a percentage is computed from. Per-call models
// use their call price; token models use the input price per million tokens
// (ratio × 2 is the upstream convention this deployment already uses). An
// expression-priced model has no single number — its price is a function of
// usage — so it reports zero even when a stale ratio is still stored next to
// the expression.
func (snapshot priceSnapshot) comparablePrice() float64 {
	if strings.TrimSpace(snapshot.BillingExpr) != "" {
		return 0
	}
	if snapshot.ModelPrice > 0 {
		return snapshot.ModelPrice
	}
	if snapshot.ModelRatio > 0 {
		return snapshot.ModelRatio * 2
	}
	return 0
}

// RecordModelPriceSnapshot appends one row per model whose fingerprint differs
// from its newest row.
//
// Called after a pricing option is saved. Failure is logged, never returned:
// a history write must not reject an otherwise valid price change.
func RecordModelPriceSnapshot() {
	// GetPricing() 有一分钟缓存。刚保存的价格还没进缓存，不刷新就比对等于拿旧值
	// 跟自己比：这一笔改动不会被记录，下一笔的百分比还会跟错误的基准相减。
	RefreshPricing()
	pricings := GetPricing()
	now := common.GetTimestamp()

	latest := make(map[string]ModelPriceHistory, len(pricings))
	var rows []ModelPriceHistory
	if err := DB.
		Where("model_name IN ?", pricingModelNames(pricings)).
		Order("model_name, effective_at DESC, id DESC").
		Find(&rows).Error; err != nil {
		common.SysLog("model price history: read failed: " + err.Error())
		return
	}
	for _, row := range rows {
		if _, seen := latest[row.ModelName]; !seen {
			latest[row.ModelName] = row
		}
	}

	var inserts []ModelPriceHistory
	for _, pricing := range pricings {
		if pricing.ModelName == "" {
			continue
		}
		snapshot := buildPriceSnapshot(pricing)
		hash := snapshot.fingerprint()
		if previous, ok := latest[pricing.ModelName]; ok && previous.PriceHash == hash {
			continue
		}
		payload, err := json.Marshal(snapshot)
		if err != nil {
			continue
		}
		inserts = append(inserts, ModelPriceHistory{
			ModelName:   pricing.ModelName,
			PriceHash:   hash,
			Comparable:  snapshot.comparablePrice(),
			Snapshot:    string(payload),
			EffectiveAt: now,
			CreatedAt:   now,
		})
	}
	if len(inserts) == 0 {
		return
	}
	if err := DB.CreateInBatches(&inserts, 100).Error; err != nil {
		common.SysLog("model price history: write failed: " + err.Error())
		return
	}
	trimPriceHistory()
}

func pricingModelNames(pricings []Pricing) []string {
	names := make([]string, 0, len(pricings))
	for _, pricing := range pricings {
		if pricing.ModelName != "" {
			names = append(names, pricing.ModelName)
		}
	}
	sort.Strings(names)
	return names
}

// trimPriceHistory keeps the newest priceHistoryKeep rows per model.
func trimPriceHistory() {
	var names []string
	if err := DB.Model(&ModelPriceHistory{}).
		Distinct().
		Pluck("model_name", &names).Error; err != nil {
		return
	}
	for _, name := range names {
		var keep []int
		if err := DB.Model(&ModelPriceHistory{}).
			Where("model_name = ?", name).
			Order("effective_at DESC, id DESC").
			Limit(priceHistoryKeep).
			Pluck("id", &keep).Error; err != nil || len(keep) == 0 {
			continue
		}
		DB.Where("model_name = ? AND id NOT IN ?", name, keep).
			Delete(&ModelPriceHistory{})
	}
}

// ModelPriceChange is what the plaza renders next to a price.
type ModelPriceChange struct {
	// Previous is the comparable price before the newest change.
	Previous float64 `json:"previous,omitempty"`
	// Current is the comparable price now.
	Current float64 `json:"current,omitempty"`
	// ChangePercent is negative for a drop. Zero means "cannot compare"
	// (either the previous price was zero or only one row exists).
	ChangePercent float64 `json:"change_percent,omitempty"`
	// ChangedAt is the moment the newest price took effect.
	ChangedAt int64 `json:"changed_at,omitempty"`
}

// GetModelPriceChanges returns the newest change per model, for the catalog.
//
// Only the two newest rows matter; the query is scoped to the sellable names so
// a long history of delisted models never enters the result.
func GetModelPriceChanges(modelNames []string) (map[string]ModelPriceChange, error) {
	changes := make(map[string]ModelPriceChange, len(modelNames))
	if len(modelNames) == 0 {
		return changes, nil
	}

	var rows []ModelPriceHistory
	if err := DB.
		Where("model_name IN ?", modelNames).
		Order("model_name, effective_at DESC, id DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}

	grouped := make(map[string][]ModelPriceHistory, len(modelNames))
	for _, row := range rows {
		grouped[row.ModelName] = append(grouped[row.ModelName], row)
	}

	for name, history := range grouped {
		current := history[0]
		change := ModelPriceChange{
			Current:   current.Comparable,
			ChangedAt: current.EffectiveAt,
		}
		if len(history) > 1 {
			change.Previous = history[1].Comparable
			// Zero on either side means there is no single number to compare.
			// A switch from a fixed price to a billing expression would
			// otherwise read as a 100% drop while the charge never changed.
			if change.Previous > 0 && change.Current > 0 {
				change.ChangePercent = (change.Current - change.Previous) / change.Previous
			}
		}
		// A model with a single row has no change to report, only "priced at".
		if len(history) > 1 {
			changes[name] = change
		}
	}
	return changes, nil
}
