// Inspect the configured login history table. Pass -apply to add missing logout fields.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	driver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"shop/internal/config"
	"shop/internal/database"
	"shop/internal/model"
)

func main() {
	apply := flag.Bool("apply", false, "Add missing login history columns and unique index")
	flag.Parse()
	if err := run(*apply); err != nil {
		log.Fatal(err)
	}
}

func run(apply bool) error {
	if _, err := config.Load(); err != nil {
		return err
	}
	cfg, err := driver.ParseDSN(database.DSN())
	if err != nil {
		return fmt.Errorf("invalid database configuration")
	}
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 5*time.Second, 45*time.Second, 45*time.Second
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db = db.WithContext(ctx)
	var schema string
	if err := db.Raw("SELECT DATABASE()").Scan(&schema).Error; err != nil {
		return err
	}
	record := &model.LoginRecord{}
	fmt.Println("Target:", cfg.Addr, schema, record.TableName())
	m := db.Migrator()
	if apply {
		if !m.HasTable(record) {
			if err := m.CreateTable(record); err != nil {
				return err
			}
		} else {
			for _, field := range []string{"EventType", "LogoutKey"} {
				if !m.HasColumn(record, field) {
					if err := m.AddColumn(record, field); err != nil {
						return err
					}
				}
			}
			if !m.HasIndex(record, "idx_shop_login_records_logout_key") {
				if err := m.CreateIndex(record, "idx_shop_login_records_logout_key"); err != nil {
					return err
				}
			}
		}
	}
	var columns []struct{ Name, Kind, Nullable, DefaultValue string }
	if err := db.Raw("SELECT column_name AS name,column_type AS kind,is_nullable AS nullable,COALESCE(column_default,'(NULL)') AS default_value FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? ORDER BY ordinal_position", record.TableName()).Scan(&columns).Error; err != nil {
		return err
	}
	for _, c := range columns {
		fmt.Println(c.Name, c.Kind, "nullable="+c.Nullable, "default="+c.DefaultValue)
	}
	var indexes []string
	if err := db.Raw("SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name=? AND non_unique=0 GROUP BY index_name HAVING COUNT(*)=1 AND MIN(column_name)='logout_key'", record.TableName()).Scan(&indexes).Error; err != nil {
		return err
	}
	fmt.Println("Unique indexes on logout_key:", indexes)
	if len(columns) == 0 {
		fmt.Println("Table absent")
		return nil
	}
	var rows int64
	if err := db.Model(record).Count(&rows).Error; err != nil {
		return err
	}
	fmt.Println("Rows:", rows)
	if m.HasColumn(record, "EventType") {
		var totals []struct {
			EventType string
			Total     int64
		}
		if err := db.Model(record).Select("event_type, COUNT(*) AS total").Group("event_type").Scan(&totals).Error; err != nil {
			return err
		}
		for _, r := range totals {
			fmt.Println(r.EventType, r.Total)
		}
	}
	return nil
}
