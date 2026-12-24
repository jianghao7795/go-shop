package api

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"shop/internal/model"
)

// placeOrder runs inside the caller's transaction, including any cart consumption.
func placeOrder(tx *gorm.DB, user string, addressID, couponID uint, items []model.OrderItem, expected *model.Price) (model.Order, error) {
	var order model.Order
	var addr model.Address
	err := tx.Where("id = ? AND user_id = ?", addressID, user).First(&addr).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return order, badCart("收货地址不存在，请重新选择")
	}
	if err != nil {
		return order, err
	}
	var amount model.Price
	for _, item := range items {
		amount += item.Price * model.Price(item.Quantity)
	}
	if couponID != 0 {
		var uc model.UserCoupon
		err := tx.Where("id = ? AND user_id = ?", couponID, user).First(&uc).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return order, badCart("优惠券不存在")
		}
		if err != nil {
			return order, err
		}
		var coupon model.Coupon
		err = tx.First(&coupon, uc.CouponID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return order, badCart("优惠券不存在")
		}
		if err != nil {
			return order, err
		}
		if !couponInPeriod(&coupon, time.Now()) {
			return order, badCart("优惠券不在有效期")
		}
		if amount < coupon.MinAmount {
			return order, badCart("未达到优惠券使用门槛")
		}
		amount, _ = applyCouponDiscount(amount, &coupon)
	}
	if expected != nil && amount != *expected {
		return order, &shopError{409, "订单金额已变化，请刷新后确认"}
	}
	order = model.Order{OrderNo: generateOrderNo(), UserID: user, Status: model.OrderStatusPending, LifecycleVersion: 1, Amount: amount, UserCouponID: couponID, Receiver: addr.Name, Phone: addr.Phone, Region: addr.Region, Detail: addr.Detail, Items: items}
	if err := reserveResources(tx, &order); err != nil {
		return order, err
	}
	if amount == 0 {
		if err := settleReserved(tx, &order, "free", ""); err != nil {
			return order, err
		}
	}
	err = tx.Create(&order).Error
	return order, err
}

func itemStock(tx *gorm.DB, item model.OrderItem) *gorm.DB {
	if item.SkuID > 0 {
		return tx.Model(&model.ProductSku{}).Where("id = ? AND product_id = ?", item.SkuID, item.ProductID)
	}
	return tx.Model(&model.Product{}).Where("id = ?", item.ProductID)
}

func reserveResources(tx *gorm.DB, o *model.Order) error {
	if o.ResourcesReserved {
		return nil
	}
	for _, item := range o.Items {
		if item.ProductID <= 0 || item.Quantity <= 0 {
			continue
		}
		r := itemStock(tx, item).Where("stock >= ?", item.Quantity).Update("stock", gorm.Expr("stock - ?", item.Quantity))
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return badCart("商品库存不足，请重新选择数量")
		}
	}
	if o.UserCouponID != 0 {
		r := tx.Model(&model.UserCoupon{}).Where("id = ? AND user_id = ? AND status = ?", o.UserCouponID, o.UserID, model.UserCouponStatusUnused).Updates(map[string]any{"status": model.UserCouponStatusReserved, "used_order_no": o.OrderNo})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return badCart("优惠券已使用或已被其他订单占用")
		}
	}
	o.ResourcesReserved = true
	return nil
}

func settleReserved(tx *gorm.DB, o *model.Order, method, tradeNo string) error {
	now := time.Now()
	if o.UserCouponID != 0 {
		r := tx.Model(&model.UserCoupon{}).Where("id = ? AND used_order_no = ? AND status = ?", o.UserCouponID, o.OrderNo, model.UserCouponStatusReserved).Updates(map[string]any{"status": model.UserCouponStatusUsed, "used_at": now})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("优惠券预留记录异常")
		}
	}
	for _, item := range o.Items {
		if item.ProductID <= 0 || item.Quantity <= 0 {
			continue
		}
		if err := tx.Model(&model.Product{}).Where("id = ?", item.ProductID).Update("sales", gorm.Expr("sales + ?", item.Quantity)).Error; err != nil {
			return err
		}
	}
	o.ResourcesReserved, o.StockDeducted = false, true
	o.Status, o.PayMethod, o.TradeNo, o.PaidAt = model.OrderStatusPaid, method, tradeNo, &now
	return nil
}

// The order transition and release share a transaction. Competing callbacks and
// repeated close notifications cannot return the same resources twice.
func closePending(tx *gorm.DB, id uint, claim *int64) error {
	var o model.Order
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id)
	if err := q.First(&o).Error; err != nil {
		return err
	}
	if o.Status != model.OrderStatusPending || (claim != nil && o.PaymentGatewayUntil != *claim) {
		if claim == nil || o.Status == model.OrderStatusCancelled {
			return nil
		}
		return &shopError{409, "订单状态已变化，请刷新"}
	}
	if o.ResourcesReserved {
		for _, item := range o.Items {
			if item.ProductID <= 0 || item.Quantity <= 0 {
				continue
			}
			if err := itemStock(tx.Unscoped(), item).Update("stock", gorm.Expr("stock + ?", item.Quantity)).Error; err != nil {
				return err
			}
		}
		if o.UserCouponID != 0 {
			if err := tx.Model(&model.UserCoupon{}).Where("id = ? AND used_order_no = ? AND status = ?", o.UserCouponID, o.OrderNo, model.UserCouponStatusReserved).Updates(map[string]any{"status": model.UserCouponStatusUnused, "used_order_no": "", "used_at": nil}).Error; err != nil {
				return err
			}
		}
	}
	return tx.Model(&o).Updates(map[string]any{"status": model.OrderStatusCancelled, "resources_reserved": false, "payment_gateway_until": 0, "payment_closing": false, "payment_qr": ""}).Error
}

func invalidateOrderProducts(o model.Order) {
	for _, it := range o.Items {
		invalidateProductCache(it.ProductID)
	}
}
