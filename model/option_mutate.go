package model

import (
	"errors"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// optionWriteMu 让本进程内的 MutateOption 串行。跨实例互斥靠事务里的
// SELECT ... FOR UPDATE 行锁；本地互斥同时兜住没有 FOR UPDATE 的 SQLite。
var optionWriteMu sync.Mutex

// ErrOptionWriteConflict 表示调用方读到的基线不再是数据库里的当前值：
// 期间有别的写入提交了，调用方必须重读后再决定是否覆盖。
var ErrOptionWriteConflict = errors.New("option changed by another writer")

// MutateOption 在一个事务里对 options 表的一行做读-改-写：
//
//  1. 事务内 SELECT ... FOR UPDATE 锁住该行，其它实例的写者会在这里排队；
//  2. 把数据库里的当前原始值交给 mutate —— 不能用本机 OptionMap 缓存，
//     它要等同步任务或周期重载才追上其它节点；
//  3. 校验、UPDATE 与 options 同步任务同事务提交；
//  4. 提交成功后才刷新本机 OptionMap。
//
// mutate 返回原值时视为无变化：不写库、不加同步任务；需要落库的规范化
// （比如给旧记录补 id）必须作为新的返回值交回。
func MutateOption(key string, mutate func(current string) (string, error)) (string, error) {
	optionWriteMu.Lock()
	defer optionWriteMu.Unlock()

	var stored, next string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var row Option
		err := lockForUpdate(tx).Where(&Option{Key: key}).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// FOR UPDATE 只能锁已存在的行：先占位再锁。
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
				Create(&Option{Key: key}).Error; err != nil {
				return err
			}
			err = lockForUpdate(tx).Where(&Option{Key: key}).First(&row).Error
		}
		if err != nil {
			return err
		}
		stored = row.Value
		value, err := mutate(stored)
		if err != nil {
			return err
		}
		next = value
		if value == stored {
			return nil
		}
		if err := tx.Model(&Option{}).Where(&Option{Key: key}).
			Update("value", value).Error; err != nil {
			return err
		}
		if err := bumpSyncTopic(tx, SyncTopicOptions); err != nil {
			// 同步任务失败不阻断写入：周期全量重载会追上，与 BumpSyncTopic 同口径。
			common.SysError(common.LogText("failed to bump sync topic %s: %v", SyncTopicOptions, err))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if next != stored {
		if err := updateOptionMap(key, next); err != nil {
			return "", err
		}
	}
	return next, nil
}
