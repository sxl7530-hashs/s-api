package model

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	BatchUpdateTypeUserQuota = iota
	BatchUpdateTypeTokenQuota
	BatchUpdateTypeUsedQuota
	BatchUpdateTypeChannelUsedQuota
	BatchUpdateTypeRequestCount
	BatchUpdateTypeCount // if you add a new type, you need to add a new map and a new lock
)

var batchUpdateStores []map[int]int
var batchUpdateLocks []sync.Mutex
var batchUpdateInFlightUserQuota map[int]int
var batchUpdateRunLock sync.Mutex

// Balance reads and writes for the same wallet share a lock without blocking
// request handlers that only need to enqueue quota changes.
var batchUserQuotaLocks [64]sync.Mutex

func batchUserQuotaLock(id int) *sync.Mutex {
	return &batchUserQuotaLocks[uint(id)%uint(len(batchUserQuotaLocks))]
}

func init() {
	for range BatchUpdateTypeCount {
		batchUpdateStores = append(batchUpdateStores, make(map[int]int))
		batchUpdateLocks = append(batchUpdateLocks, sync.Mutex{})
	}
}

func InitBatchUpdater() {
	gopool.Go(func() {
		for {
			time.Sleep(time.Duration(common.BatchUpdateInterval) * time.Second)
			batchUpdate()
		}
	})
}

func addNewRecord(type_ int, id int, value int) {
	batchUpdateLocks[type_].Lock()
	defer batchUpdateLocks[type_].Unlock()
	addBatchDeltaLocked(type_, id, value)
}

func addBatchDeltaLocked(type_ int, id int, value int) {
	old := batchUpdateStores[type_][id]
	sum := old + value
	if (value > 0 && sum < old) || (value < 0 && sum > old) {
		common.SysError(common.LogText("batch update overflow: type=%d id=%d old=%d value=%d", type_, id, old, value))
		if value > 0 {
			sum = math.MaxInt
		} else {
			sum = math.MinInt
		}
	}
	batchUpdateStores[type_][id] = sum
}

func batchUpdate() {
	batchUpdateRunLock.Lock()
	defer batchUpdateRunLock.Unlock()

	// check if there's any data to update
	hasData := false
	for i := range BatchUpdateTypeCount {
		batchUpdateLocks[i].Lock()
		if len(batchUpdateStores[i]) > 0 {
			hasData = true
			batchUpdateLocks[i].Unlock()
			break
		}
		batchUpdateLocks[i].Unlock()
	}

	if !hasData {
		return
	}

	common.SysLog(common.LogText("batch update started"))
	stores := make([]map[int]int, BatchUpdateTypeCount)
	for i := range BatchUpdateTypeCount {
		batchUpdateLocks[i].Lock()
		stores[i] = batchUpdateStores[i]
		batchUpdateStores[i] = make(map[int]int)
		if i == BatchUpdateTypeUserQuota {
			batchUpdateInFlightUserQuota = stores[i]
		}
		batchUpdateLocks[i].Unlock()
	}
	defer func() {
		batchUpdateLocks[BatchUpdateTypeUserQuota].Lock()
		batchUpdateInFlightUserQuota = nil
		batchUpdateLocks[BatchUpdateTypeUserQuota].Unlock()
	}()

	for i, store := range stores {
		if i == BatchUpdateTypeUserQuota || i == BatchUpdateTypeUsedQuota || i == BatchUpdateTypeRequestCount {
			continue
		}
		for key, value := range store {
			switch i {
			case BatchUpdateTypeTokenQuota:
				err := increaseTokenQuota(key, value)
				if err != nil {
					common.SysLog(common.LogText("failed to batch update token quota: %s", err.Error()))
				}
			case BatchUpdateTypeChannelUsedQuota:
				updateChannelUsedQuota(key, value)
			}
		}
	}

	userQuotaStore := stores[BatchUpdateTypeUserQuota]
	usedQuotaStore := stores[BatchUpdateTypeUsedQuota]
	requestCountStore := stores[BatchUpdateTypeRequestCount]

	userIDs := make(map[int]struct{}, len(userQuotaStore)+len(usedQuotaStore)+len(requestCountStore))
	for key := range userQuotaStore {
		userIDs[key] = struct{}{}
	}
	for key := range usedQuotaStore {
		userIDs[key] = struct{}{}
	}
	for key := range requestCountStore {
		userIDs[key] = struct{}{}
	}
	for key := range userIDs {
		quotaDelta := userQuotaStore[key]
		if quotaDelta == 0 {
			_ = updateUserQuotaUsedQuotaAndRequestCount(key, 0, usedQuotaStore[key], requestCountStore[key])
			continue
		}
		lock := batchUserQuotaLock(key)
		lock.Lock()
		err := updateUserQuotaUsedQuotaAndRequestCount(key, quotaDelta, usedQuotaStore[key], requestCountStore[key])
		batchUpdateLocks[BatchUpdateTypeUserQuota].Lock()
		delete(batchUpdateInFlightUserQuota, key)
		if err != nil {
			addBatchDeltaLocked(BatchUpdateTypeUserQuota, key, quotaDelta)
		}
		batchUpdateLocks[BatchUpdateTypeUserQuota].Unlock()
		lock.Unlock()
	}
	common.SysLog(common.LogText("batch update finished"))
}

func RecordExist(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func shouldUpdateRedis(fromDB bool, err error) bool {
	return common.RedisEnabled && fromDB && err == nil
}
