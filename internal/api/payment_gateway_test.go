package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"shop/internal/model"
)

// Deliver the paid callback while the gateway still holds its response. The
// callback must commit before the caller resumes, even with one SQL connection.
func TestCallbackDuringGatewayCall(t *testing.T) {
	for _, operation := range []string{"precreate", "close"} {
		t.Run(operation, func(t *testing.T) {
			db := newTestDB(t)
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			pool.SetMaxOpenConns(1)
			t.Cleanup(func() { pool.Close() })
			order := model.Order{OrderNo: "in-flight", Status: model.OrderStatusPending, Amount: 100, PaymentStarted: operation == "close"}
			if err := db.Create(&order).Error; err != nil {
				t.Fatal(err)
			}
			entered := make(chan struct{})
			release := make(chan struct{})
			wait := func() { close(entered); <-release }
			gatewayDone := make(chan error, 1)
			if operation == "precreate" {
				payer := &mockPayer{preCreate: func(context.Context, string, string, string) (string, error) { wait(); return "local-test-qr", nil }}
				go func() {
					_, err := preparePayment(context.Background(), db, payer, order.ID, order.UserID)
					gatewayDone <- err
				}()
			} else {
				payer := &lifecyclePayer{closeFn: func() error { wait(); return nil }}
				go func() {
					_, err := cancelPendingOrder(context.Background(), db, payer, order.ID, &order.UserID)
					gatewayDone <- err
				}()
			}
			select {
			case <-entered:
			case err := <-gatewayDone:
				t.Fatalf("gateway exited before call: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("gateway was not reached")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = markPaid(db.WithContext(ctx), order.ID, "callback-transaction")
			cancel()
			close(release)
			gatewayErr := <-gatewayDone
			if err != nil {
				t.Fatalf("callback could not commit during gateway operation: %v", err)
			}
			var conflict *shopError
			if !errors.As(gatewayErr, &conflict) || conflict.status != 409 {
				t.Fatalf("expected state change after callback, got %v", gatewayErr)
			}
			var saved model.Order
			if err := db.First(&saved, order.ID).Error; err != nil {
				t.Fatal(err)
			}
			if saved.Status != model.OrderStatusPaid || saved.TradeNo != "callback-transaction" || saved.PaymentQR != "" {
				t.Fatal("late gateway response changed payment state")
			}
		})
	}
}
