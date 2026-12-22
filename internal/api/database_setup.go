package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"gorm.io/gorm"
	"shop/internal/model"
)

// MigrateDatabase upgrades the schema and initializes the data needed by the API.
// The standalone command and server startup share the same migration sequence.
func MigrateDatabase(db *gorm.DB) error {
	if db.Dialector.Name() != "mysql" {
		return migrateDatabase(db)
	}
	// MySQL advisory locks belong to one connection, including during schema changes.
	return db.Connection(func(conn *gorm.DB) error {
		// Start every GORM operation with a clean statement on the pinned connection.
		conn = conn.Session(&gorm.Session{NewDB: true})
		var schema string
		if err := conn.Raw("SELECT DATABASE()").Scan(&schema).Error; err != nil {
			return err
		}
		// Coordinate with cmd/cart-migrate, which also repairs legacy cart lines.
		lockName := fmt.Sprintf("shop-cart-migration-%x", sha256.Sum256([]byte(schema)))[:60]
		var acquired int
		if err := conn.Raw("SELECT GET_LOCK(?, 10)", lockName).Scan(&acquired).Error; err != nil {
			return err
		}
		if acquired != 1 {
			return fmt.Errorf("another database migration is running")
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn.WithContext(ctx).Exec("SELECT RELEASE_LOCK(?)", lockName)
		}()
		return migrateDatabase(conn)
	})
}

func migrateDatabase(db *gorm.DB) error {
	if err := migratePricesToCents(db); err != nil {
		return fmt.Errorf("legacy prices: %w", err)
	}
	if err := migrateCartLines(db); err != nil {
		return fmt.Errorf("cart lines: %w", err)
	}
	if err := db.AutoMigrate(
		&model.Product{},
		&model.User{},
		&model.LoginMobile{},
		&model.LoginRecord{},
		&smsChallenge{},
		&model.Address{},
		&model.Order{},
		&model.OrderRead{},
		&model.Notification{},
		&model.Category{},
		&model.Coupon{},
		&model.Role{},
		&model.UserRole{},
		&model.Permission{},
		&model.RolePermission{},
		&model.Review{},
		&model.UserCoupon{},
		&model.CartItem{},
		&model.CartState{},
		&model.CheckoutRequest{},
		&model.ProductSku{},
		&model.SupportTicket{},
		&model.SupportMessage{},
	); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	if err := migrateOrderLifecycle(db); err != nil {
		return fmt.Errorf("order lifecycle: %w", err)
	}
	if err := db.Transaction(seedDatabase); err != nil {
		return fmt.Errorf("initial data: %w", err)
	}
	return nil
}

func seedEmptyTable[T any](db *gorm.DB, initial []T) error {
	var count int64
	var row T
	if err := db.Unscoped().Model(&row).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 || len(initial) == 0 {
		return nil
	}
	rows := append([]T(nil), initial...)
	return db.Create(&rows).Error
}

func seedDatabase(db *gorm.DB) error {
	if err := seedEmptyTable(db, model.FallbackProducts); err != nil {
		return err
	}
	if err := seedEmptyTable(db, model.Categories); err != nil {
		return err
	}
	if err := seedEmptyTable(db, model.Coupons); err != nil {
		return err
	}
	start, end := model.DefaultCouponPeriod()
	if err := db.Model(&model.Coupon{}).Where("start_at IS NULL").Update("start_at", start).Error; err != nil {
		return err
	}
	if err := db.Model(&model.Coupon{}).Where("end_at IS NULL").Update("end_at", end).Error; err != nil {
		return err
	}
	for _, p := range model.SeedPermissions {
		if err := db.Unscoped().Where(model.Permission{Code: p.Code}).Attrs(p).FirstOrCreate(&model.Permission{}).Error; err != nil {
			return err
		}
	}
	var admin model.Role
	if err := db.Where(model.Role{Name: model.RoleAdmin}).Attrs(model.Role{Description: "超级管理员"}).FirstOrCreate(&admin).Error; err != nil {
		return err
	}
	if err := db.Where(model.Role{Name: model.RoleCustomer}).Attrs(model.Role{Description: "普通用户"}).FirstOrCreate(&model.Role{}).Error; err != nil {
		return err
	}
	var permissions []model.Permission
	if err := db.Find(&permissions).Error; err != nil {
		return err
	}
	for _, p := range permissions {
		link := model.RolePermission{RoleID: admin.ID, PermissionID: p.ID}
		if err := db.Where(link).FirstOrCreate(&link).Error; err != nil {
			return err
		}
	}
	if !db.Migrator().HasColumn(&model.User{}, "role") {
		return nil
	}
	var users []model.User
	if err := db.Select("id").Where("role = ?", model.RoleAdmin).Find(&users).Error; err != nil {
		return err
	}
	for _, u := range users {
		link := model.UserRole{UserID: u.ID, RoleID: admin.ID}
		if err := db.Where(link).FirstOrCreate(&link).Error; err != nil {
			return err
		}
	}
	return nil
}
