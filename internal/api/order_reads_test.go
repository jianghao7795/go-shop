package api

import (
	"encoding/json"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
	"reflect"
	"shop/internal/model"
	"testing"
)

func TestOrderBadgeReads(t *testing.T)      { checkOrderBadgeReads(t, newTestDB(t)) }
func TestMySQLOrderBadgeReads(t *testing.T) { checkOrderBadgeReads(t, mysqlCartTestDB(t)) }

func checkOrderBadgeReads(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&model.OrderRead{}); err != nil {
		t.Fatal(err)
	}
	orders := []model.Order{
		{UserID: "alice", OrderNo: "badge-a", Status: model.OrderStatusPending},
		{UserID: "alice", OrderNo: "badge-b", Status: model.OrderStatusPending},
		{UserID: "bob", OrderNo: "badge-c", Status: model.OrderStatusShipped},
	}
	if err := db.Create(&orders).Error; err != nil {
		t.Fatal(err)
	}
	counts := func(user, path string, want map[string]int) {
		t.Helper()
		c, w := cartCtx(t, "GET", path, "")
		c.Set("JWT_PAYLOAD", jwt.MapClaims{"user": user})
		countOrdersByStatus(db)(c)
		requireStatus(t, w, 200)
		var got struct {
			Total    int
			ByStatus map[string]int
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, n := range want {
			total += n
		}
		if got.Total != total || !reflect.DeepEqual(got.ByStatus, want) {
			t.Fatalf("counts for %s: got %+v, want %v", user, got, want)
		}
	}
	read := func(items ...viewedOrder) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"items": items})
		if err != nil {
			t.Fatal(err)
		}
		c, w := cartCtx(t, "PUT", "/api/orders/read", string(body))
		markOrdersRead(db)(c)
		c.Writer.WriteHeaderNow()
		requireStatus(t, w, 204)
	}
	const unread = "/api/orders/counts?unread=true"
	counts("alice", unread, map[string]int{"pending": 2})
	first := viewedOrder{ID: orders[0].ID, Status: "pending"}
	read(first, viewedOrder{ID: orders[2].ID, Status: "shipped"})
	read(first)
	counts("alice", unread, map[string]int{"pending": 1})
	counts("bob", unread, map[string]int{"shipped": 1})
	counts("alice", "/api/orders/counts", map[string]int{"pending": 2})
	read(viewedOrder{ID: orders[1].ID, Status: "pending"})
	counts("alice", unread, map[string]int{})
	if err := db.Model(&orders[0]).Updates(map[string]any{"status": "aftersale", "aftersale_status": "requested"}).Error; err != nil {
		t.Fatal(err)
	}
	read(first)
	counts("alice", unread, map[string]int{"aftersale": 1})
	read(viewedOrder{ID: orders[0].ID, Status: "aftersale", AftersaleStatus: "requested"})
	counts("alice", unread, map[string]int{})
	if err := db.Model(&orders[0]).Update("aftersale_status", "returning").Error; err != nil {
		t.Fatal(err)
	}
	counts("alice", unread, map[string]int{"aftersale": 1})
}
