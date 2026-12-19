package api

import (
	"math/rand"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/microcosm-cc/bluemonday"
	"gorm.io/gorm"

	"shop/internal/model"
)

// parsePagination 解析分页参数，page 从 1 起，pageSize 上限 100。
func parsePagination(c *gin.Context) (page, pageSize int) {
	page, _ = strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}
	pageSize, _ = strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

// adminListUsers 分页返回全部用户（含昵称/手机号/状态）。
func adminListUsers(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		page, pageSize := parsePagination(c)
		var total int64
		db.Model(&model.User{}).Count(&total)
		var users []model.User
		if err := db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&users).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": users, "total": total, "page": page, "pageSize": pageSize})
	}
}

// adminUpdateUserStatus 禁用/启用用户（status: 1 正常，0 禁用）。
func adminUpdateUserStatus(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法用户 ID"})
			return
		}
		var req struct {
			Status int `json:"status"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || (req.Status != 0 && req.Status != 1) {
			c.JSON(http.StatusBadRequest, gin.H{"message": "status 必须是 0 或 1"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var target model.User
		if err := db.First(&target, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "用户不存在"})
			return
		}
		if req.Status == 0 && hasPermission(effectivePermissions(db, target.Username), "user:manage") {
			c.JSON(http.StatusForbidden, gin.H{"message": "不能禁用管理员账号"})
			return
		}
		if err := db.Model(&model.User{}).Where("id = ?", id).Update("status", req.Status).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "更新成功"})
	}
}

type productPayload struct {
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	Detail        *string     `json:"detail"`
	Price         model.Price `json:"price"`
	OriginalPrice model.Price `json:"originalPrice"`
	Emoji         string      `json:"emoji"`
	Color         string      `json:"color"`
	Category      string      `json:"category"`
	OnShelf       *bool       `json:"onShelf"`
	Featured      *bool       `json:"featured"`
	Stock         *int        `json:"stock"`
}

func validateProduct(p productPayload) string {
	if strings.TrimSpace(p.Name) == "" {
		return "商品名称不能为空"
	}
	if p.Price < 0 || p.OriginalPrice < 0 {
		return "价格不能为负"
	}
	if p.Stock != nil && *p.Stock < 0 {
		return "库存不能为负"
	}
	if strings.TrimSpace(p.Category) == "" {
		return "请选择分类"
	}
	return ""
}

// sanitizeProductDetail 用白名单清洗商品详情 HTML，防 XSS。
func sanitizeProductDetail(html string) string {
	p := bluemonday.UGCPolicy()
	p.AllowRelativeURLs(true)
	p.AllowElements("table", "thead", "tbody", "tr", "th", "td", "hr")
	p.AllowAttrs("colspan", "rowspan").OnElements("th", "td")
	return p.Sanitize(html)
}

func adminListProducts(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		page, pageSize := parsePagination(c)
		var total int64
		db.Model(&model.Product{}).Count(&total)
		var items []model.Product
		if err := db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total, "page": page, "pageSize": pageSize})
	}
}

// adminReview 是后台评价列表项：在评价基础上附带商品名。
type adminReview struct {
	model.Review
	ProductName string `json:"productName"`
}

// adminListReviews 分页返回全部评价（附带商品名）。
func adminListReviews(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		page, pageSize := parsePagination(c)
		var total int64
		db.Model(&model.Review{}).Count(&total)
		var reviews []model.Review
		if err := db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&reviews).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		names := map[int]string{}
		if len(reviews) > 0 {
			pids := make([]int, 0, len(reviews))
			for _, r := range reviews {
				pids = append(pids, r.ProductID)
			}
			var products []model.Product
			db.Where("id IN ?", pids).Find(&products)
			for _, p := range products {
				names[p.ID] = p.Name
			}
		}
		items := make([]adminReview, 0, len(reviews))
		for _, r := range reviews {
			items = append(items, adminReview{Review: r, ProductName: names[r.ProductID]})
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total, "page": page, "pageSize": pageSize})
	}
}

func adminCreateProduct(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var p productPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if msg := validateProduct(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		detail := ""
		if p.Detail != nil {
			detail = sanitizeProductDetail(*p.Detail)
		}
		item := model.Product{Name: p.Name, Description: p.Description, Detail: detail, Price: p.Price, OriginalPrice: p.OriginalPrice, Emoji: p.Emoji, Color: p.Color, Category: p.Category}
		if p.OnShelf != nil {
			item.OnShelf = *p.OnShelf
		} else {
			item.OnShelf = true
		}
		if p.Featured != nil {
			item.Featured = *p.Featured
		}
		if p.Stock != nil {
			item.Stock = *p.Stock
		} else {
			item.Stock = 100
		}
		if err := db.Create(&item).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "创建失败"})
			return
		}
		invalidateProductCache(item.ID)
		c.JSON(http.StatusOK, item)
	}
}

func adminUpdateProduct(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法商品 ID"})
			return
		}
		var p productPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if msg := validateProduct(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		updates := model.Product{
			Name: p.Name, Description: p.Description, Price: p.Price, OriginalPrice: p.OriginalPrice,
			Emoji: p.Emoji, Color: p.Color, Category: p.Category,
		}
		// Select includes explicit zero values. Add optional fields only when supplied.
		fields := []string{"Name", "Description", "Price", "OriginalPrice", "Emoji", "Color", "Category"}
		if p.Detail != nil {
			updates.Detail = sanitizeProductDetail(*p.Detail)
			fields = append(fields, "Detail")
		}
		if p.OnShelf != nil {
			updates.OnShelf = *p.OnShelf
			fields = append(fields, "OnShelf")
		}
		if p.Featured != nil {
			updates.Featured = *p.Featured
			fields = append(fields, "Featured")
		}
		if p.Stock != nil {
			updates.Stock = *p.Stock
			fields = append(fields, "Stock")
		}
		if err := db.First(&model.Product{}, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "商品不存在"})
			return
		}
		if err := db.Model(&model.Product{}).Where("id = ?", id).Select(fields).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新失败"})
			return
		}
		invalidateProductCache(id)
		c.JSON(http.StatusOK, gin.H{"message": "更新成功"})
	}
}

func adminDeleteProduct(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法商品 ID"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var product model.Product
		if err := db.First(&product, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "商品不存在"})
			return
		}
		deleteUploadedFiles(product.Detail)
		res := db.Delete(&model.Product{}, id)
		if res.Error != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "删除失败"})
			return
		}
		if res.RowsAffected == 0 {
			c.JSON(http.StatusNotFound, gin.H{"message": "商品不存在"})
			return
		}
		invalidateProductCache(id)
		c.JSON(http.StatusOK, gin.H{"message": "删除成功"})
	}
}

// adminToggleFeatured 切换商品「优选好物」标记。
func adminToggleFeatured(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法商品 ID"})
			return
		}
		var req struct {
			Featured bool `json:"featured"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		if err := db.First(&model.Product{}, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "商品不存在"})
			return
		}
		if err := db.Model(&model.Product{}).Where("id = ?", id).Update("featured", req.Featured).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新失败"})
			return
		}
		invalidateProductCache(id)
		c.JSON(http.StatusOK, gin.H{"message": "已更新"})
	}
}

type categoryPayload struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Icon string `json:"icon"`
	Note string `json:"note"`
}

func validateCategory(p categoryPayload) string {
	if strings.TrimSpace(p.Key) == "" || strings.TrimSpace(p.Name) == "" {
		return "分类 key 和名称不能为空"
	}
	return ""
}

// isDuplicateKey 判断错误是否为数据库唯一键冲突（MySQL 1062）。
func isDuplicateKey(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Duplicate entry")
}

func adminListCategories(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var items []model.Category
		if err := db.Order("id DESC").Find(&items).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		c.JSON(http.StatusOK, items)
	}
}

func adminCreateCategory(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var p categoryPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if msg := validateCategory(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var existing model.Category
		if err := db.Where("key = ?", p.Key).First(&existing).Error; err == nil {
			c.JSON(http.StatusConflict, gin.H{"message": "分类 key 已存在"})
			return
		}
		item := model.Category{Key: p.Key, Name: p.Name, Icon: p.Icon, Note: p.Note}
		if err := db.Create(&item).Error; err != nil {
			if isDuplicateKey(err) {
				c.JSON(http.StatusConflict, gin.H{"message": "分类 key 已存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"message": "创建失败"})
			return
		}
		invalidateCategoryCache()
		c.JSON(http.StatusOK, item)
	}
}

func adminUpdateCategory(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法分类 ID"})
			return
		}
		var p categoryPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if msg := validateCategory(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var existing model.Category
		if err := db.Where("key = ? AND id != ?", p.Key, id).First(&existing).Error; err == nil {
			c.JSON(http.StatusConflict, gin.H{"message": "分类 key 已存在"})
			return
		}
		updates := model.Category{Key: p.Key, Name: p.Name, Icon: p.Icon, Note: p.Note}
		if err := db.First(&model.Category{}, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "分类不存在"})
			return
		}
		if err := db.Model(&model.Category{}).Where("id = ?", id).
			Select("Key", "Name", "Icon", "Note").Updates(updates).Error; err != nil {
			if isDuplicateKey(err) {
				c.JSON(http.StatusConflict, gin.H{"message": "分类 key 已存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新失败"})
			return
		}
		invalidateCategoryCache()
		c.JSON(http.StatusOK, gin.H{"message": "更新成功"})
	}
}

func adminDeleteCategory(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法分类 ID"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		res := db.Delete(&model.Category{}, id)
		if res.Error != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "删除失败"})
			return
		}
		if res.RowsAffected == 0 {
			c.JSON(http.StatusNotFound, gin.H{"message": "分类不存在"})
			return
		}
		invalidateCategoryCache()
		c.JSON(http.StatusOK, gin.H{"message": "删除成功"})
	}
}

// adminListOrders 分页返回全部订单（可选 ?status= 过滤，无用户隔离）。
func adminListOrders(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		page, pageSize := parsePagination(c)
		status := c.Query("status")
		q := db.Model(&model.Order{})
		if status != "" {
			q = q.Where("status = ?", status)
		}
		var total int64
		q.Count(&total)
		var list []model.Order
		if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": list, "total": total, "page": page, "pageSize": pageSize})
	}
}

// adminGetOrder 按 id 查询单个订单（无用户隔离）。
func adminGetOrder(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "无效的订单"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var order model.Order
		if err := db.Where("id = ?", id).First(&order).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "订单不存在"})
			return
		}
		c.JSON(http.StatusOK, order)
	}
}

// adminUpdateOrderStatus 管理员更新任意订单状态，并通知订单所属用户。
func adminUpdateOrderStatus(db *gorm.DB, hub *notificationHub, payers ...alipayPayer) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "无效的订单"})
			return
		}
		var req struct {
			Status string `json:"status" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法状态"})
			return
		}
		switch req.Status {
		case model.OrderStatusPending, model.OrderStatusPaid, model.OrderStatusShipped, model.OrderStatusCompleted, model.OrderStatusAftersale, model.OrderStatusFinished, model.OrderStatusCancelled:
		default:
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法状态"})
			return
		}
		var order model.Order
		if err := db.Where("id = ?", id).First(&order).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "订单不存在"})
			return
		}
		if req.Status == model.OrderStatusCancelled {
			var payer alipayPayer
			if len(payers) > 0 {
				payer = payers[0]
			}
			if _, err := cancelPendingOrder(c.Request.Context(), db, payer, order.ID, nil); err != nil {
				c.JSON(409, gin.H{"message": err.Error()})
				return
			}
		} else if order.Status == model.OrderStatusCompleted && req.Status == model.OrderStatusFinished {
			r := db.Model(&model.Order{}).Where("id = ? AND status = ?", id, model.OrderStatusCompleted).Update("status", req.Status)
			if r.Error != nil || r.RowsAffected == 0 {
				c.JSON(409, gin.H{"message": "订单状态已变化，请刷新"})
				return
			}
		} else {
			c.JSON(400, gin.H{"message": "请使用发货或售后操作，不能直接修改支付状态"})
			return
		}
		text := statusText[req.Status]
		if text == "" {
			text = req.Status
		}
		notify(db, hub, order.UserID, model.NotificationTypeOrder, "订单状态更新",
			"您的订单 "+order.OrderNo+" 已更新为 "+text, order.OrderNo)
		c.JSON(http.StatusOK, gin.H{"message": "已更新"})
	}
}

type couponPayload struct {
	Title     string      `json:"title"`
	Amount    model.Price `json:"amount"`
	MinAmount model.Price `json:"minAmount"`
	Condition string      `json:"condition"`
	StartAt   string      `json:"startAt"` // 2006-01-02 15:04:05
	EndAt     string      `json:"endAt"`
}

func validateCoupon(p couponPayload) string {
	if strings.TrimSpace(p.Title) == "" {
		return "券标题不能为空"
	}
	if p.Amount <= 0 || p.MinAmount < 0 {
		return "金额不合法"
	}
	return ""
}

// parseCouponTime 依次尝试多种时间格式，兼容前端回传的 RFC3339(Nano) 与
// "2006-01-02 15:04:05" 字符串，返回第一个能解析成功的时间。
func parseCouponTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// parseCouponPeriod 解析优惠券有效期；两个时间都为空时使用默认有效期。
func parseCouponPeriod(p couponPayload) (time.Time, time.Time, bool) {
	if strings.TrimSpace(p.StartAt) == "" && strings.TrimSpace(p.EndAt) == "" {
		start, end := model.DefaultCouponPeriod()
		return start, end, true
	}
	if strings.TrimSpace(p.StartAt) == "" || strings.TrimSpace(p.EndAt) == "" {
		return time.Time{}, time.Time{}, false
	}
	startAt, ok := parseCouponTime(p.StartAt)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	endAt, ok := parseCouponTime(p.EndAt)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	if !startAt.Before(endAt) {
		return time.Time{}, time.Time{}, false
	}
	return startAt, endAt, true
}

func adminListCoupons(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var items []model.Coupon
		if err := db.Order("id DESC").Find(&items).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		c.JSON(http.StatusOK, items)
	}
}

func adminCreateCoupon(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var p couponPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if msg := validateCoupon(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		startAt, endAt, ok := parseCouponPeriod(p)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"message": "有效期不合法"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		item := model.Coupon{Title: p.Title, Amount: p.Amount, MinAmount: p.MinAmount, Condition: p.Condition, StartAt: startAt, EndAt: endAt}
		if err := db.Create(&item).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "创建失败"})
			return
		}
		c.JSON(http.StatusOK, item)
	}
}

func adminUpdateCoupon(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法优惠券 ID"})
			return
		}
		var p couponPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if msg := validateCoupon(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		startAt, endAt, ok := parseCouponPeriod(p)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"message": "有效期不合法"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		updates := model.Coupon{
			Title: p.Title, Amount: p.Amount, MinAmount: p.MinAmount,
			Condition: p.Condition, StartAt: startAt, EndAt: endAt,
		}
		if err := db.First(&model.Coupon{}, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "优惠券不存在"})
			return
		}
		if err := db.Model(&model.Coupon{}).Where("id = ?", id).
			Select("Title", "Amount", "MinAmount", "Condition", "StartAt", "EndAt").Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "更新成功"})
	}
}

func adminDeleteCoupon(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法优惠券 ID"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		res := db.Delete(&model.Coupon{}, id)
		if res.Error != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "删除失败"})
			return
		}
		if res.RowsAffected == 0 {
			c.JSON(http.StatusNotFound, gin.H{"message": "优惠券不存在"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "删除成功"})
	}
}

// adminSendNotification 给指定用户（或全体）发送站内通知；random 为 true 时由后台随机延时后发送。
func adminSendNotification(db *gorm.DB, hub *notificationHub) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Username string `json:"username"` // 空 = 广播给所有人
			Title    string `json:"title"`
			Content  string `json:"content"`
			Random   bool   `json:"random"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Content) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": "标题和内容不能为空"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		username := strings.TrimSpace(req.Username)
		if username != "" {
			var u model.User
			if err := db.Where("username = ?", username).First(&u).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"message": "用户不存在"})
				return
			}
		}

		send := func() {
			if username != "" {
				notify(db, hub, username, model.NotificationTypeCoupon, req.Title, req.Content, "")
				return
			}
			var users []model.User
			if err := db.Find(&users).Error; err != nil {
				return
			}
			for _, u := range users {
				notify(db, hub, u.Username, model.NotificationTypeCoupon, req.Title, req.Content, "")
			}
		}

		if req.Random {
			// 随机延时 30 秒 ~ 10 分钟后发送
			delay := time.Duration(30+rand.Intn(571)) * time.Second
			time.AfterFunc(delay, send)
			c.JSON(http.StatusOK, gin.H{"message": "已提交后台，将随机发送"})
			return
		}
		send()
		c.JSON(http.StatusOK, gin.H{"message": "已发送"})
	}
}

type rolePayload struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	PermissionIDs []uint `json:"permissionIds"`
}

func validateRole(p rolePayload) string {
	if strings.TrimSpace(p.Name) == "" {
		return "角色名不能为空"
	}
	return ""
}

// roleView 是角色列表/详情返回结构，permissionIds 由 role_permissions 填充。
type roleView struct {
	ID            uint   `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	PermissionIDs []uint `json:"permissionIds"`
}

func rolePermissionIDs(db *gorm.DB, roleID uint) []uint {
	var ids []uint
	db.Model(&model.RolePermission{}).Where("role_id = ?", roleID).Pluck("permission_id", &ids)
	if ids == nil {
		ids = []uint{}
	}
	return ids
}

func toRoleView(db *gorm.DB, r model.Role) roleView {
	return roleView{ID: r.ID, Name: r.Name, Description: r.Description, PermissionIDs: rolePermissionIDs(db, r.ID)}
}

// rewriteRolePermissions 重写角色的权限关联（先删后建）。
func rewriteRolePermissions(tx *gorm.DB, roleID uint, permIDs []uint) error {
	if err := tx.Where("role_id = ?", roleID).Delete(&model.RolePermission{}).Error; err != nil {
		return err
	}
	for _, pid := range permIDs {
		if err := tx.Create(&model.RolePermission{RoleID: roleID, PermissionID: pid}).Error; err != nil {
			return err
		}
	}
	return nil
}

func adminListRoles(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var items []model.Role
		if err := db.Order("id ASC").Find(&items).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		views := make([]roleView, 0, len(items))
		for _, r := range items {
			views = append(views, toRoleView(db, r))
		}
		c.JSON(http.StatusOK, views)
	}
}

func adminCreateRole(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var p rolePayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		p.Name = strings.TrimSpace(p.Name)
		if msg := validateRole(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		// 校验权限 ID 都存在
		if len(p.PermissionIDs) > 0 {
			var cnt int64
			db.Model(&model.Permission{}).Where("id IN ?", p.PermissionIDs).Count(&cnt)
			if int(cnt) != len(p.PermissionIDs) {
				c.JSON(http.StatusBadRequest, gin.H{"message": "存在无效权限"})
				return
			}
		}
		// 防提权：不可授予 user:manage
		var userPerm model.Permission
		if db.Where("code = ?", "user:manage").First(&userPerm).Error == nil && slices.Contains(p.PermissionIDs, userPerm.ID) {
			c.JSON(http.StatusForbidden, gin.H{"message": "不能授予用户管理权限"})
			return
		}
		if p.Name == model.RoleAdmin || p.Name == model.RoleCustomer {
			c.JSON(http.StatusConflict, gin.H{"message": "角色名已存在"})
			return
		}
		var existing model.Role
		if err := db.Where("name = ?", p.Name).First(&existing).Error; err == nil {
			c.JSON(http.StatusConflict, gin.H{"message": "角色名已存在"})
			return
		}
		item := model.Role{Name: p.Name, Description: p.Description}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&item).Error; err != nil {
				return err
			}
			return rewriteRolePermissions(tx, item.ID, p.PermissionIDs)
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "创建失败"})
			return
		}
		invalidatePermCache()
		c.JSON(http.StatusOK, toRoleView(db, item))
	}
}

func adminUpdateRole(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法角色 ID"})
			return
		}
		var p rolePayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		p.Name = strings.TrimSpace(p.Name)
		if msg := validateRole(p); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var existing model.Role
		if err := db.First(&existing, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "角色不存在"})
			return
		}
		if existing.Name == model.RoleAdmin || existing.Name == model.RoleCustomer {
			c.JSON(http.StatusForbidden, gin.H{"message": "内置角色不可修改"})
			return
		}
		// 校验权限 ID 都存在
		if len(p.PermissionIDs) > 0 {
			var cnt int64
			db.Model(&model.Permission{}).Where("id IN ?", p.PermissionIDs).Count(&cnt)
			if int(cnt) != len(p.PermissionIDs) {
				c.JSON(http.StatusBadRequest, gin.H{"message": "存在无效权限"})
				return
			}
		}
		// 防提权：不可授予 user:manage
		var userPerm model.Permission
		if db.Where("code = ?", "user:manage").First(&userPerm).Error == nil && slices.Contains(p.PermissionIDs, userPerm.ID) {
			c.JSON(http.StatusForbidden, gin.H{"message": "不能授予用户管理权限"})
			return
		}
		var dup model.Role
		if err := db.Where("name = ? AND id != ?", p.Name, id).First(&dup).Error; err == nil {
			c.JSON(http.StatusConflict, gin.H{"message": "角色名已存在"})
			return
		}
		existing.Name = p.Name
		existing.Description = p.Description
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			return rewriteRolePermissions(tx, existing.ID, p.PermissionIDs)
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新失败"})
			return
		}
		invalidatePermCache()
		c.JSON(http.StatusOK, gin.H{"message": "更新成功"})
	}
}

func adminDeleteRole(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法角色 ID"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var existing model.Role
		if err := db.First(&existing, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "角色不存在"})
			return
		}
		if existing.Name == model.RoleAdmin || existing.Name == model.RoleCustomer {
			c.JSON(http.StatusForbidden, gin.H{"message": "内置角色不可删除"})
			return
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("role_id = ?", id).Delete(&model.RolePermission{}).Error; err != nil {
				return err
			}
			if err := tx.Where("role_id = ?", id).Delete(&model.UserRole{}).Error; err != nil {
				return err
			}
			return tx.Delete(&model.Role{}, id).Error
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "删除失败"})
			return
		}
		invalidatePermCache()
		c.JSON(http.StatusOK, gin.H{"message": "删除成功"})
	}
}

// adminListPermissions 返回全部权限点（按 id 升序）。
func adminListPermissions(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var items []model.Permission
		if err := db.Order("id ASC").Find(&items).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "查询失败"})
			return
		}
		c.JSON(http.StatusOK, items)
	}
}

type permissionPayload struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// adminCreatePermission 新建权限点，code 唯一。
func adminCreatePermission(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var p permissionPayload
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		p.Code = strings.TrimSpace(p.Code)
		p.Name = strings.TrimSpace(p.Name)
		if p.Code == "" || p.Name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": "code 和名称不能为空"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var existing model.Permission
		if err := db.Where("code = ?", p.Code).First(&existing).Error; err == nil {
			c.JSON(http.StatusConflict, gin.H{"message": "权限 code 已存在"})
			return
		}
		item := model.Permission{Code: p.Code, Name: p.Name, Path: p.Path}
		if err := db.Create(&item).Error; err != nil {
			if isDuplicateKey(err) {
				c.JSON(http.StatusConflict, gin.H{"message": "权限 code 已存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"message": "创建失败"})
			return
		}
		invalidatePermCache()
		c.JSON(http.StatusOK, item)
	}
}

// adminDeletePermission 删除权限点；被角色引用时拒绝删除。
func adminDeletePermission(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法权限 ID"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var cnt int64
		db.Model(&model.RolePermission{}).Where("permission_id = ?", id).Count(&cnt)
		if cnt > 0 {
			c.JSON(http.StatusConflict, gin.H{"message": "权限点已被角色引用，无法删除"})
			return
		}
		res := db.Delete(&model.Permission{}, id)
		if res.Error != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "删除失败"})
			return
		}
		if res.RowsAffected == 0 {
			c.JSON(http.StatusNotFound, gin.H{"message": "权限不存在"})
			return
		}
		invalidatePermCache()
		c.JSON(http.StatusOK, gin.H{"message": "删除成功"})
	}
}

// adminCreateSku 给商品添加一个规格（独立价格与库存）。
func adminCreateSku(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		pid, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法商品 ID"})
			return
		}
		var req struct {
			Specs string      `json:"specs"`
			Price model.Price `json:"price"`
			Stock int         `json:"stock"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if strings.TrimSpace(req.Specs) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": "规格不能为空"})
			return
		}
		if req.Price < 0 || req.Stock < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"message": "价格或库存不能为负"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		if db.First(&model.Product{}, pid).Error != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "商品不存在"})
			return
		}
		sku := model.ProductSku{ProductID: pid, Specs: strings.TrimSpace(req.Specs), Price: req.Price, Stock: req.Stock}
		if err := db.Create(&sku).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "创建失败"})
			return
		}
		invalidateProductCache(pid)
		c.JSON(http.StatusOK, sku)
	}
}

// adminDeleteSku 删除商品规格。
func adminDeleteSku(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法规格 ID"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		var sku model.ProductSku
		if err := db.First(&sku, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "规格不存在"})
			return
		}
		if err := db.Delete(&model.ProductSku{}, id).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "删除失败"})
			return
		}
		invalidateProductCache(sku.ProductID)
		c.JSON(http.StatusOK, gin.H{"message": "删除成功"})
	}
}

func adminGetUserRoles(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法用户 ID"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		if err := db.First(&model.User{}, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "用户不存在"})
			return
		}
		var roleIDs []uint
		db.Model(&model.UserRole{}).Where("user_id = ?", id).Pluck("role_id", &roleIDs)
		c.JSON(http.StatusOK, gin.H{"roleIds": roleIDs})
	}
}

func adminSetUserRoles(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法用户 ID"})
			return
		}
		var req struct {
			RoleIDs []uint `json:"roleIds"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		if err := db.First(&model.User{}, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "用户不存在"})
			return
		}
		// 校验所有角色都存在
		if len(req.RoleIDs) > 0 {
			var cnt int64
			db.Model(&model.Role{}).Where("id IN ?", req.RoleIDs).Count(&cnt)
			if int(cnt) != len(req.RoleIDs) {
				c.JSON(http.StatusBadRequest, gin.H{"message": "存在无效角色"})
				return
			}
		}
		var adminRole model.Role
		if db.Where("name = ?", model.RoleAdmin).First(&adminRole).Error == nil {
			if slices.Contains(req.RoleIDs, adminRole.ID) {
				c.JSON(http.StatusForbidden, gin.H{"message": "不能分配内置管理员角色"})
				return
			}
		}
		// 事务内删除并重建，避免部分写入
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("user_id = ?", id).Delete(&model.UserRole{}).Error; err != nil {
				return err
			}
			for _, rid := range req.RoleIDs {
				if err := tx.Create(&model.UserRole{UserID: uint(id), RoleID: rid}).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新失败"})
			return
		}
		invalidatePermCache()
		c.JSON(http.StatusOK, gin.H{"message": "已更新"})
	}
}
