package model

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestSettledUserQuotaDuringBatchFlush(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector = sqlite.Open(":memory:")
			switch dialect {
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "quota_flush_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
			require.NoError(t, db.AutoMigrate(&User{}))
			t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(&User{})) })

			previousDB, previousRedis := DB, common.RedisEnabled
			DB, common.RedisEnabled = db, false
			t.Cleanup(func() { DB, common.RedisEnabled = previousDB, previousRedis })
			resetBatchUpdateTestState(t)
			common.BatchUpdateEnabled = true
			user := createReserveTestUser(t, 100)
			require.NoError(t, DecreaseUserQuota(user.Id, 25, false))
			balance, err := GetSettledUserQuota(user.Id)
			require.NoError(t, err)
			require.Equal(t, 75, balance)

			flushing, release, flushed := make(chan struct{}), make(chan struct{}), make(chan struct{})
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:pause_batch_flush", func(tx *gorm.DB) {
				close(flushing)
				<-release
				tx.AddError(errors.New("test: write did not execute"))
			}))
			go func() {
				defer close(flushed)
				batchUpdate()
			}()
			releaseWrite := sync.OnceFunc(func() { close(release) })
			t.Cleanup(func() {
				releaseWrite()
				<-flushed
			})
			select {
			case <-flushing:
			case <-time.After(5 * time.Second):
				t.Fatal("batch failed to reach the database")
			}

			enqueued := make(chan struct{})
			go func() {
				addNewRecord(BatchUpdateTypeUserQuota, user.Id, -10)
				close(enqueued)
			}()
			select {
			case <-enqueued:
			case <-time.After(5 * time.Second):
				// Release the write before reporting failure so the old code can exit.
				t.Error("a paused database write blocked a new quota delta")
			}

			releaseWrite()
			<-flushed
			<-enqueued
			require.NoError(t, db.Callback().Update().Remove("test:pause_batch_flush"))
			require.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
			balance, err = GetSettledUserQuota(user.Id)
			require.NoError(t, err)
			require.Equal(t, 65, balance)
			batchUpdate()
			require.Equal(t, 65, getUserQuotaFromDB(t, user.Id))
			balance, err = GetSettledUserQuota(user.Id)
			require.NoError(t, err)
			require.Equal(t, 65, balance)
		})
	}
}
