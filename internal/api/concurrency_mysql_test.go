package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"shop/internal/model"
	"sync"
	"testing"
)

// Release all requests together, then inspect the committed MySQL state.
func concurrentResponses(router http.Handler, requests []*http.Request) []*httptest.ResponseRecorder {
	start := make(chan struct{})
	responses := make([]*httptest.ResponseRecorder, len(requests))
	var wg sync.WaitGroup
	for i, req := range requests {
		responses[i] = httptest.NewRecorder()
		wg.Go(func() { <-start; router.ServeHTTP(responses[i], req) })
	}
	close(start)
	wg.Wait()
	return responses
}

func TestMySQLConcurrentDefaultAddresses(t *testing.T) {
	db := mysqlCartTestDB(t)
	if err := db.AutoMigrate(&model.User{}, &model.LoginRecord{}); err != nil {
		t.Fatal(err)
	}
	seedLoginUser(t, db, "address-owner", "test-password")
	addresses := []model.Address{{UserID: "address-owner", IsDefault: true}, {UserID: "address-owner"}, {UserID: "address-owner"}, {UserID: "other", IsDefault: true}}
	if err := db.Create(&addresses).Error; err != nil {
		t.Fatal(err)
	}
	router := testAppRouter(t, db, nil)
	token := loginTestToken(t, router, "address-owner", "test-password")
	var requests []*http.Request
	for _, a := range addresses[1:3] {
		req := httptest.NewRequest("PUT", fmt.Sprintf("/api/addresses/%d/default", a.ID), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		requests = append(requests, req)
	}
	for _, r := range concurrentResponses(router, requests) {
		requireStatus(t, r, 200)
	}
	var selected []model.Address
	if err := db.Where("is_default = ?", true).Order("id").Find(&selected).Error; err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 || (selected[0].ID != addresses[1].ID && selected[0].ID != addresses[2].ID) || selected[1].ID != addresses[3].ID {
		t.Fatalf("defaults after concurrent writes: %+v", selected)
	}
}

func TestMySQLConcurrentPaymentCallbacks(t *testing.T) {
	db := mysqlCartTestDB(t)
	product := model.Product{Name: "callback", Price: 100, Stock: 10}
	if err := db.Create(&product).Error; err != nil {
		t.Fatal(err)
	}
	order := model.Order{OrderNo: "duplicate-callback", Status: model.OrderStatusPending, Amount: 200, Items: []model.OrderItem{{ProductID: product.ID, Quantity: 2}}}
	if err := db.Create(&order).Error; err != nil {
		t.Fatal(err)
	}
	payer := &mockPayer{decode: func(context.Context, url.Values) (string, string, string, string, error) {
		return alipayStatusSuccess, "test-trade", order.OrderNo, "2.00", nil
	}}
	router := testAppRouter(t, db, payer)
	var requests []*http.Request
	for range 4 {
		requests = append(requests, httptest.NewRequest("POST", "/api/pay/alipay/notify", nil))
	}
	for _, r := range concurrentResponses(router, requests) {
		requireStatus(t, r, 200)
		if r.Body.String() != "success" {
			t.Fatalf("callback response: %q", r.Body.String())
		}
	}
	if err := db.First(&product, product.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&order, order.ID).Error; err != nil {
		t.Fatal(err)
	}
	if product.Stock != 8 || product.Sales != 2 || order.Status != model.OrderStatusPaid || !order.StockDeducted || order.TradeNo != "test-trade" {
		t.Fatalf("after duplicate callbacks: stock=%d sales=%d status=%s deducted=%t", product.Stock, product.Sales, order.Status, order.StockDeducted)
	}
}
