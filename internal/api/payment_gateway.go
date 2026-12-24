package api

import (
	"context"
	"net/http"
	"time"

	"gorm.io/gorm"
	"shop/internal/logx"
	"shop/internal/model"
)

const gatewayTimeout = 10 * time.Second

// A claim serializes precreation and closure across servers without keeping a
// database connection open during the gateway call. An abandoned claim expires.
func claimPaymentGateway(ctx context.Context, db *gorm.DB, id uint, user *string, closing bool) (model.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*gatewayTimeout)
	defer cancel()
	scoped := db.WithContext(ctx).Model(&model.Order{}).Where("id = ?", id)
	if user != nil {
		scoped = scoped.Where("user_id = ?", *user)
	}
	for {
		var order model.Order
		if err := scoped.Session(&gorm.Session{}).First(&order).Error; err != nil {
			return order, err
		}
		if closing && order.Status == model.OrderStatusCancelled {
			return order, nil
		}
		if order.Status != model.OrderStatusPending {
			return order, &shopError{http.StatusBadRequest, "订单状态已变化，请刷新"}
		}
		now := time.Now()
		if !closing {
			if order.PaymentClosing {
				return order, &shopError{http.StatusConflict, "订单正在取消，请刷新支付状态"}
			}
			if !now.Before(order.CreatedAt.Add(paymentWindow)) {
				return order, &shopError{http.StatusBadRequest, "订单已超过付款期限，请重新下单"}
			}
			if order.PaymentQR != "" {
				return order, nil
			}
		}
		if order.PaymentGatewayUntil <= now.UnixMilli() {
			until := now.Add(3 * gatewayTimeout).UnixMilli()
			q := scoped.Session(&gorm.Session{}).Where("status = ? AND payment_gateway_until = ?", model.OrderStatusPending, order.PaymentGatewayUntil)
			updates := map[string]any{"payment_gateway_until": until}
			if closing {
				// A payment may have started since the read, even if its claim has already finished.
				q = q.Where("COALESCE(payment_started, ?) = ?", false, order.PaymentStarted)
				updates["payment_closing"] = true
				updates["payment_qr"] = ""
			} else {
				q = q.Where("payment_closing = ? AND (payment_qr IS NULL OR payment_qr = '') AND created_at > ?", false, now.Add(-paymentWindow))
				updates["payment_started"] = true
			}
			result := q.Updates(updates)
			if result.Error != nil {
				return order, result.Error
			}
			if result.RowsAffected == 1 {
				order.PaymentGatewayUntil = until
				return order, nil
			}
		}
		select {
		case <-ctx.Done():
			return order, &shopError{http.StatusServiceUnavailable, "支付状态确认中，请稍后重试"}
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// A callback may settle the order while the gateway is responding. The claim
// holder can publish its result only while the order is still pending.
func finishGatewayCall(ctx context.Context, db *gorm.DB, order model.Order, updates map[string]any) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	updates["payment_gateway_until"] = 0
	result := db.WithContext(cleanup).Model(&model.Order{}).Where("id = ? AND status = ? AND payment_gateway_until = ?", order.ID, model.OrderStatusPending, order.PaymentGatewayUntil).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return &shopError{http.StatusConflict, "订单状态已变化，请刷新"}
	}
	return nil
}

func preparePayment(ctx context.Context, db *gorm.DB, payer alipayPayer, id uint, user string) (model.Order, error) {
	order, err := claimPaymentGateway(ctx, db, id, &user, false)
	if err != nil {
		return order, err
	}
	if !order.ResourcesReserved {
		// Outstanding orders from before reservations must also hold stock before we display a QR code.
		order, err = changeOrder(db.WithContext(ctx), id, &user, func(tx *gorm.DB, o *model.Order) error {
			if o.Status != model.OrderStatusPending || o.PaymentClosing {
				return &shopError{409, "订单状态已变化，请刷新"}
			}
			return reserveResources(tx, o)
		})
		if err != nil {
			if order.PaymentQR == "" && order.PaymentGatewayUntil != 0 {
				_ = finishGatewayCall(ctx, db, order, map[string]any{})
			}
			return order, err
		}
		invalidateOrderProducts(order)
	}
	if order.PaymentQR != "" {
		return order, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, gatewayTimeout)
	qr, callErr := payer.PreCreate(callCtx, order.OrderNo, order.Amount.YuanString(), "订单 "+order.OrderNo)
	cancel()
	updates := map[string]any{}
	expired := !time.Now().Before(order.CreatedAt.Add(paymentWindow))
	if callErr == nil && qr != "" && !expired {
		updates["payment_qr"] = qr
	}
	if err := finishGatewayCall(ctx, db, order, updates); err != nil {
		return order, err
	}
	if callErr != nil || qr == "" {
		logx.L().Warnf("alipay precreate failed for order %s", order.OrderNo)
		return order, &shopError{http.StatusBadGateway, "支付下单失败，请稍后重试"}
	}
	if expired {
		return order, &shopError{http.StatusBadRequest, "订单已超过付款期限，请重新下单"}
	}
	order.PaymentQR = qr
	return order, nil
}
