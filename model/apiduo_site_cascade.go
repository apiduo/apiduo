package model

import (
	"reflect"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// cascadeDeleteTargetIDs extracts non-zero primary keys from the delete's target value(s).
func cascadePKQueryConstraint(tx *gorm.DB, dest interface{}) (interface{}, []interface{}, bool) {
	if tx.Statement.Schema == nil || dest == nil {
		return nil, nil, false
	}
	_, foreignValues := schema.GetIdentityFieldValuesMap(tx.Statement.Context, reflect.ValueOf(dest), tx.Statement.Schema.PrimaryFields)
	if len(foreignValues) == 0 {
		return nil, nil, false
	}
	column, values := schema.ToQueryValues(tx.Statement.Table, tx.Statement.Schema.PrimaryFieldDBNames, foreignValues)
	return column, values, true
}

// cascadeIDSubQuery builds `SELECT id FROM <table> WHERE <caller conditions> AND id IN (...)` for
// the rows GORM is about to hard-delete. Returns nil if no safe filter can be established.
func cascadeIDSubQuery(tx *gorm.DB, model interface{}, dest interface{}, includeSoftDeleteFilter bool) *gorm.DB {
	hasWhere := false
	subQ := tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}).Model(model).Select("id")
	if !includeSoftDeleteFilter {
		subQ = subQ.Unscoped()
	}
	if whereClause, ok := tx.Statement.Clauses["WHERE"]; ok {
		if w, ok := whereClause.Expression.(clause.Where); ok && len(w.Exprs) > 0 {
			exprs := w.Exprs
			if !includeSoftDeleteFilter {
				filtered := make([]clause.Expression, 0, len(exprs))
				for _, ex := range exprs {
					// Exclude GORM's injected soft-delete filter (`deleted_at IS NULL`)
					if _, isEq := ex.(clause.Eq); isEq {
						if c, ok := ex.(clause.Eq); ok {
							cs, _ := c.Column.(clause.Column)
							if cs.Name == "deleted_at" {
								continue
							}
						}
					}
					filtered = append(filtered, ex)
				}
				exprs = filtered
			}
			if len(exprs) > 0 {
				hasWhere = true
				subQ = subQ.Clauses(clause.Where{Exprs: exprs})
			}
		}
	}
	col, vals, hasPK := cascadePKQueryConstraint(tx, dest)
	if hasPK {
		if c, ok := col.(clause.Column); ok {
			subQ = subQ.Where(clause.IN{Column: c, Values: vals})
		} else if cs, ok := col.([]clause.Column); ok {
			subQ = subQ.Where(clause.IN{Column: cs[0], Values: vals})
		}
	}
	if !hasWhere && !hasPK {
		return nil
	}
	return subQ
}

// BeforeDelete removes apiduo_site_subscription_pool_meta rows for subscriptions about to be deleted.
// Pool merges delete duplicate subscription rows after maintaining meta on the surviving pool,
// so keying strictly on the deleted rows' ids never affects surviving pools.
func (u *UserSubscription) BeforeDelete(tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil || !tx.Migrator().HasTable(&SiteSubscriptionPoolMeta{}) {
		return nil
	}
	subQ := cascadeIDSubQuery(tx, &UserSubscription{}, tx.Statement.Dest, false)
	if subQ == nil {
		return nil
	}
	return tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}).
		Where("user_subscription_id IN (?)", subQ).
		Delete(&SiteSubscriptionPoolMeta{}).Error
}

// BeforeDelete cleans apiduo_site_user_remind_prefs for hard-deleted users only (Unscoped=true).
// Soft deletes keep reminder preferences so restoring an account preserves user settings.
func (u *User) BeforeDelete(tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil || !tx.Statement.Unscoped || !tx.Migrator().HasTable(&SiteUserRemindPref{}) {
		return nil
	}
	subQ := cascadeIDSubQuery(tx, &User{}, tx.Statement.Dest, false)
	if subQ == nil {
		return nil
	}
	return tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}).
		Where("user_id IN (?)", subQ).
		Delete(&SiteUserRemindPref{}).Error
}
