package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"shop/internal/logx"
	"shop/internal/model"
)

var errPaymentQuery = errors.New("payment query failed")

func orderPaymentStatus(order model.Order) string {
	switch order.Status {
	case model.OrderStatusPending:
		return "pending"
	case model.OrderStatusPaid, model.OrderStatusShipped, model.OrderStatusCompleted, model.OrderStatusFinished:
		return "paid"
	case model.OrderStatusAftersale:
		return "aftersale"
	case model.OrderStatusCancelled:
		return "closed"
	case model.OrderStatusRefunded:
		return "refunded"
	default:
		return "unknown"
	}
}

func paymentStatusResponse(order model.Order) gin.H {
	return gin.H{"status": orderPaymentStatus(order), "orderStatus": order.Status, "expiresAt": order.CreatedAt.Add(paymentWindow), "serverTime": time.Now()}
}

// Pre-upgrade orders could remain pending even after a coupon covered the total.
func resolveFreeOrder(db *gorm.DB, order *model.Order) error {
	if order.Status != model.OrderStatusPending {
		return nil
	}
	updated, err := changeOrder(db, order.ID, &order.UserID, func(tx *gorm.DB, o *model.Order) error {
		if o.Status != model.OrderStatusPending {
			return nil
		}
		if o.PaymentClosing || !time.Now().Before(o.CreatedAt.Add(paymentWindow)) || o.Receiver == "" || o.Phone == "" || o.Region == "" || o.Detail == "" {
			if err := closePending(tx, o.ID, nil); err != nil {
				return err
			}
			return tx.First(o, o.ID).Error
		}
		if err := reserveResources(tx, o); err != nil {
			return err
		}
		return settleReserved(tx, o, "free", "")
	})
	if err == nil {
		*order = updated
		invalidateOrderProducts(updated)
	}
	return err
}

// syncOrderPayment is used by the cashier and the background reconciliation task.
// Positive payments require a verified gateway result.
func syncOrderPayment(ctx context.Context, db *gorm.DB, payer alipayPayer, order *model.Order) error {
	if order.Status == model.OrderStatusPending && order.Amount == 0 && len(order.Items) != 0 {
		return resolveFreeOrder(db.WithContext(ctx), order)
	}
	if order.Status != model.OrderStatusPending || payer == nil {
		return nil
	}
	status, tradeNo, amount, err := payer.Query(ctx, order.OrderNo)
	if err != nil {
		return fmt.Errorf("%w: %v", errPaymentQuery, err)
	}
	ctxDB := db.WithContext(ctx)
	switch status {
	case alipayStatusSuccess, alipayStatusFinished:
		if !alipayAmountMatches(amount, order.Amount) {
			return fmt.Errorf("%w: amount mismatch for %s", errPaymentQuery, order.OrderNo)
		}
		if err := markPaid(ctxDB, order.ID, tradeNo); err != nil {
			return err
		}
	case alipayStatusClosed:
		if err := ctxDB.Transaction(func(tx *gorm.DB) error { return closePending(tx, order.ID, nil) }); err != nil {
			return err
		}
		invalidateOrderProducts(*order)
	}
	// A callback or cancellation may have changed the order during the query.
	return ctxDB.First(order, order.ID).Error
}

// processPaymentBatch uses a cursor so a slow/failing old payment cannot prevent
// subsequent orders from being checked. The caller retains the cursor between runs.
func processPaymentBatch(ctx context.Context, db *gorm.DB, payer alipayPayer, hub *notificationHub, afterID uint, now time.Time) (uint, paymentBatchStats, error) {
	var stats paymentBatchStats
	eligible := func() *gorm.DB {
		return db.WithContext(ctx).Model(&model.Order{}).Where("status = ? AND (amount = 0 OR payment_started = ? OR payment_closing = ? OR created_at <= ?)", model.OrderStatusPending, true, true, now.Add(-paymentWindow))
	}
	var orders []model.Order
	started := time.Now()
	err := eligible().Where("id > ?", afterID).Order("id ASC").Limit(100).Find(&orders).Error
	stats.FetchTime = time.Since(started)
	stats.Selected = len(orders)
	if err != nil {
		return afterID, stats, err
	}
	// Sample the whole eligible queue before processing, independently of the paging cursor.
	var oldest model.Order
	sample := eligible().Select("created_at").Order("created_at ASC").Limit(1).Find(&oldest)
	if sample.Error != nil {
		logx.L().Warnf("payment backlog sample: %v", sample.Error)
	} else {
		age := time.Duration(0)
		if sample.RowsAffected > 0 {
			age = max(time.Duration(0), now.Sub(oldest.CreatedAt))
		}
		stats.OldestAge = &age
	}
	payer = stats.measure(payer)
	if len(orders) == 0 {
		return 0, stats, nil
	}
	for _, order := range orders {
		if err := ctx.Err(); err != nil {
			return afterID, stats, err
		}
		previousStatus := order.Status
		if (order.Amount == 0 && len(order.Items) != 0) || (payer != nil && order.PaymentStarted) {
			if err := syncOrderPayment(ctx, db, payer, &order); err != nil {
				logx.L().Warnf("reconcile payment %s: %v", order.OrderNo, err)
			}
		}
		if ctx.Err() != nil {
			return order.ID, stats, ctx.Err()
		}
		if order.Status == model.OrderStatusPending && (order.PaymentClosing || !now.Before(order.CreatedAt.Add(paymentWindow))) {
			updated, err := cancelPendingOrder(ctx, db, payer, order.ID, nil)
			if err != nil {
				logx.L().Warnf("expire order %s: %v", order.OrderNo, err)
			} else {
				order = updated
			}
		}
		if previousStatus != order.Status {
			notify(db, hub, order.UserID, model.NotificationTypeOrder, "订单支付状态更新", "订单 "+order.OrderNo+"："+statusText[order.Status], order.OrderNo)
		}
		afterID = order.ID
	}
	if len(orders) < 100 {
		return 0, stats, nil
	}
	return afterID, stats, nil
}
