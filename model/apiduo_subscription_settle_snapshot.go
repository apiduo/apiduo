package model

// SubscriptionAmountUsedSnapshot returns the subscription's current amount_used
// after a settlement committed. The pre-consume snapshot handed to RelayInfo can
// be stale when other requests pre-consume or settle concurrently; logs and the
// low-balance reminder read this value so they show the real remaining quota.
func SubscriptionAmountUsedSnapshot(userSubscriptionId int) (int64, bool) {
	if userSubscriptionId <= 0 {
		return 0, false
	}
	var stored UserSubscription
	if err := DB.Select("amount_used").First(&stored, userSubscriptionId).Error; err != nil {
		return 0, false
	}
	return stored.AmountUsed, true
}
