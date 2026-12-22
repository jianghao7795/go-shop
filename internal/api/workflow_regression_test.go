package api

import (
	"context"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"shop/internal/config"
	"shop/internal/model"
	"shop/internal/redisx"
	"testing"
	"time"
)

func testAppRouter(t *testing.T, db *gorm.DB, payer alipayPayer) *gin.Engine {
	t.Helper()
	router, err := newRouter(db, true, newNotificationHub(), payer, "", &redisx.Client{}, config.SMSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	return router
}

func TestDefaultAddressPreservedOnFailure(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&model.User{}, &model.LoginRecord{}); err != nil {
		t.Fatal(err)
	}
	seedLoginUser(t, db, "alice", "test-password")
	addresses := []model.Address{{UserID: "alice", IsDefault: true}, {UserID: "alice"}, {UserID: "bob", IsDefault: true}}
	if err := db.Create(&addresses).Error; err != nil {
		t.Fatal(err)
	}
	router := testAppRouter(t, db, nil)
	token := loginTestToken(t, router, "alice", "test-password")
	change := func(id uint) *httptest.ResponseRecorder {
		return authTestRequest(t, router, http.MethodPut, fmt.Sprintf("/api/addresses/%d/default", id), token, nil)
	}
	check := func(id uint) {
		t.Helper()
		var selected []model.Address
		if err := db.Where("user_id = ? AND is_default = ?", "alice", true).Find(&selected).Error; err != nil {
			t.Fatal(err)
		}
		if len(selected) != 1 || selected[0].ID != id {
			t.Fatalf("wrong default: %+v", selected)
		}
	}
	requireStatus(t, change(addresses[2].ID+1), 404)
	requireStatus(t, change(addresses[2].ID), 404)
	check(addresses[0].ID)
	// Force the second write to fail after the prior default was cleared.
	if err := db.Exec("CREATE TRIGGER fail_switch BEFORE UPDATE OF is_default ON shop_addresses WHEN NEW.is_default = 1 BEGIN SELECT RAISE(ABORT, 'test update failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	requireStatus(t, change(addresses[1].ID), 500)
	check(addresses[0].ID)
	if err := db.Exec("DROP TRIGGER fail_switch").Error; err != nil {
		t.Fatal(err)
	}
	requireStatus(t, change(addresses[1].ID), 200)
	requireStatus(t, change(addresses[1].ID), 200)
	check(addresses[1].ID)
}

func TestDatabaseSetupRepeatable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	checkRepeatableMigration(t, db)
}

func TestMySQLDatabaseSetupRepeatable(t *testing.T) {
	checkRepeatableMigration(t, mysqlCartTestDB(t))
}

func checkRepeatableMigration(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := MigrateDatabase(db); err != nil {
		t.Fatal(err)
	}
	var product model.Product
	if err := db.First(&product).Error; err != nil {
		t.Fatal(err)
	}
	// A subsequent startup must respect categories and permissions removed by an administrator.
	if err := db.Where("1 = 1").Delete(&model.Category{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("code = ?", model.SeedPermissions[0].Code).Delete(&model.Permission{}).Error; err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := db.Model(&model.RolePermission{}).Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	if err := MigrateDatabase(db); err != nil {
		t.Fatal(err)
	}
	var categoryCount int64
	if err := db.Model(&model.Category{}).Count(&categoryCount).Error; err != nil || categoryCount != 0 {
		t.Fatalf("removed categories after migration: count=%d err=%v", categoryCount, err)
	}
	var active int64
	if err := db.Model(&model.Permission{}).Where("code = ?", model.SeedPermissions[0].Code).Count(&active).Error; err != nil || active != 0 {
		t.Fatalf("removed permission after migration: count=%d err=%v", active, err)
	}
	var after model.Product
	if err := db.First(&after, product.ID).Error; err != nil {
		t.Fatal(err)
	}
	if product.Price <= 0 || after.Price != product.Price || before == 0 || scalarInt(t, db, "SELECT COUNT(*) FROM shop_role_permissions") != before {
		t.Fatal("repeated setup changed seeded prices or permission links")
	}
}

func TestPaymentBatchMeasurements(t *testing.T) {
	db := newTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	// An older eligible order before the page cursor must still contribute to backlog age.
	rows := []model.Order{{OrderNo: "older", Status: model.OrderStatusPending, PaymentStarted: true, CreatedAt: now.Add(-2 * time.Hour)}, {OrderNo: "page", Status: model.OrderStatusPending, PaymentStarted: true, CreatedAt: now.Add(-time.Minute)}, {OrderNo: "done", Status: model.OrderStatusPaid, CreatedAt: now.Add(-24 * time.Hour)}}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	payer := &mockPayer{query: func(context.Context, string) (string, string, string, error) {
		time.Sleep(5 * time.Millisecond)
		return alipayStatusWaitBuyerPay, "", "", nil
	}}
	_, stats, err := processPaymentBatch(context.Background(), db, payer, newNotificationHub(), rows[0].ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Selected != 1 || stats.OldestAge == nil || *stats.OldestAge != 2*time.Hour || stats.FetchTime < 0 || stats.GatewayCalls != 1 || stats.GatewayTime < 5*time.Millisecond {
		t.Fatalf("unexpected measurements: %+v", stats)
	}
}
