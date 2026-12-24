package model

import "gorm.io/gorm"

// AddTaskSubscriptionUncovered records the part of a task's quota that an
// ordinary subscription could not cover when the submission-time delta was
// capped. RefundFunding then returns only what the subscription actually paid,
// while Token/user/channel usage still goes back by the full task.Quota.
func AddTaskSubscriptionUncovered(taskID int64, uncovered int64) error {
	if taskID <= 0 || uncovered <= 0 {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var stored Task
		if err := lockForUpdate(tx).Select("id", "private_data").First(&stored, taskID).Error; err != nil {
			return err
		}
		stored.PrivateData.SubscriptionUncovered += int(uncovered)
		return tx.Model(&stored).Update("private_data", stored.PrivateData).Error
	})
}
