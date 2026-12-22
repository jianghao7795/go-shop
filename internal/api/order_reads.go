package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"shop/internal/model"
)

type viewedOrder struct {
	ID              uint   `json:"id" binding:"required"`
	Status          string `json:"status" binding:"required"`
	AftersaleStatus string `json:"aftersaleStatus"`
}

func markOrdersRead(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var req struct {
			Items []viewedOrder `json:"items" binding:"required,min=1,max=100,dive"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "无效的已读订单"})
			return
		}
		ids := make([]uint, 0, len(req.Items))
		viewed := make(map[uint]viewedOrder, len(req.Items))
		for _, item := range req.Items {
			ids = append(ids, item.ID)
			viewed[item.ID] = item
		}
		err := db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
			// A delayed acknowledgment must never hide a newer order state.
			var orders []model.Order
			if err := tx.Select("id", "status", "aftersale_status").Where("user_id = ? AND id IN ?", currentUser(c), ids).Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&orders).Error; err != nil {
				return err
			}
			receipts := make([]model.OrderRead, 0, len(orders))
			for _, o := range orders {
				item := viewed[o.ID]
				if item.Status == o.Status && item.AftersaleStatus == o.AftersaleStatus {
					receipts = append(receipts, model.OrderRead{OrderID: o.ID, Status: o.Status, AftersaleStatus: o.AftersaleStatus})
				}
			}
			if len(receipts) == 0 {
				return nil
			}
			return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "order_id"}}, DoUpdates: clause.AssignmentColumns([]string{"status", "aftersale_status"})}).Create(&receipts).Error
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "订单已读状态保存失败"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}
