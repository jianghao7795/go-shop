package api

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"shop/internal/auth"
	"shop/internal/config"
	"shop/internal/logx"
	"shop/internal/redisx"
	"time"
)

// newRouter builds the production HTTP handler without listening or starting workers.
func newRouter(db *gorm.DB, databaseReady bool, hub *notificationHub, payer alipayPayer, payDisabled string, rds *redisx.Client, smsConfig config.SMSConfig) (*gin.Engine, error) {
	router := gin.New()
	router.Use(gin.Recovery(), RequestLogger(), corsMiddleware())
	uploads := router.Group("/uploads", noSniffMiddleware())
	uploads.Static("/", "./uploads")

	jwtMiddleware, err := auth.New(db)
	if err != nil {
		return nil, err
	}
	router.GET("/api/notifications/stream", tokenFromQuery(), jwtMiddleware.MiddlewareFunc(), streamNotifications(hub, db))
	loginLimiter := newFallbackLimiter(rds, "login", time.Minute, 10)
	registerLimiter := newFallbackLimiter(rds, "register", time.Minute, 10)
	router.POST("/api/register", rateLimitMiddleware(registerLimiter), registerHandler(db))
	resetLimiter := newFallbackLimiter(rds, "password-reset", time.Minute, 10)
	router.POST("/api/password/reset", rateLimitMiddleware(resetLimiter), redeemPasswordReset(db))
	router.POST("/api/pay/alipay/notify", handleAlipayNotify(db, payer))
	router.POST("/api/cart/preview", previewCart(db))

	protected := router.Group("/api")
	protected.Use(jwtMiddleware.MiddlewareFunc())
	sms, smsErr := newSMSService(db, smsConfig)
	if smsErr != nil {
		logx.L().Warnf("SMS login disabled: %v", smsErr)
	}
	registerLoginRoutes(router, protected, db, sms, jwtMiddleware, loginLimiter, newFallbackLimiter(rds, "sms-send", time.Hour, 30), newFallbackLimiter(rds, "sms-verify", time.Minute, 20))
	protected.GET("/me", meHandler(db))
	protected.GET("/support", listSupport(db, false))
	protected.POST("/support", createSupport(db))
	protected.GET("/support/:id", supportTicket(db, false))
	protected.POST("/support/:id/messages", replySupport(db, hub, false))
	protected.PUT("/profile", updateProfile(db))
	protected.POST("/profile/avatar", uploadAvatar())
	protected.GET("/addresses", listAddresses(db))
	protected.POST("/addresses", createAddress(db))
	protected.PUT("/addresses/:id", updateAddress(db))
	protected.DELETE("/addresses/:id", deleteAddress(db))
	protected.PUT("/addresses/:id/default", setDefaultAddress(db))
	protected.GET("/orders", listOrders(db))
	protected.GET("/orders/counts", countOrdersByStatus(db))
	protected.PUT("/orders/read", markOrdersRead(db))
	protected.POST("/orders", createOrder(db))
	protected.GET("/orders/:id", getOrder(db))
	protected.POST("/orders/:id/pay", payOrder(db, payer, payDisabled))
	protected.GET("/orders/:id/pay/status", payOrderStatus(db, payer))
	protected.POST("/orders/:id/reviews", submitOrderReviews(db))
	protected.PUT("/orders/:id/status", updateOrderStatus(db, hub, payer))
	protected.POST("/orders/:id/aftersale", applyAftersale(db, hub))
	protected.PUT("/orders/:id/return", submitReturn(db))
	protected.POST("/orders/:id/aftersale/withdraw", withdrawAftersale(db, hub))
	protected.GET("/coupons", listCoupons(db, databaseReady))
	protected.GET("/coupons/mine", listMyCoupons(db))
	protected.POST("/coupons/:id/claim", claimCoupon(db))
	protected.GET("/cart", getCart(db))
	protected.PUT("/cart", putCart(db))
	protected.POST("/cart/checkout", checkoutCart(db))
	protected.GET("/notifications", listNotifications(db))
	protected.GET("/notifications/unread", unreadCount(db))
	protected.PUT("/notifications/read-all", markAllNotificationsRead(db))
	protected.PUT("/notifications/:id/read", markNotificationRead(db))
	protected.DELETE("/notifications/:id", deleteNotification(db))
	protected.DELETE("/notifications", clearNotifications(db))

	admin := router.Group("/api/admin")
	admin.Use(jwtMiddleware.MiddlewareFunc())
	admin.GET("/support", requirePermission(db, "support:manage"), listSupport(db, true))
	admin.GET("/support/:id", requirePermission(db, "support:manage"), supportTicket(db, true))
	admin.POST("/support/:id/messages", requirePermission(db, "support:manage"), replySupport(db, hub, true))
	// 用户
	admin.GET("/users", requirePermission(db, "user:manage"), adminListUsers(db))
	admin.PUT("/users/:id/status", requirePermission(db, "user:manage"), adminUpdateUserStatus(db))
	admin.PUT("/users/:id/password", requirePermission(db, "user:manage"), adminResetPassword(db))
	admin.POST("/users/:id/password-reset-code", requirePermission(db, "user:manage"), issuePasswordResetCode(db))
	// 角色
	admin.GET("/roles", requirePermission(db, "user:manage"), adminListRoles(db))
	admin.POST("/roles", requirePermission(db, "user:manage"), adminCreateRole(db))
	admin.PUT("/roles/:id", requirePermission(db, "user:manage"), adminUpdateRole(db))
	admin.DELETE("/roles/:id", requirePermission(db, "user:manage"), adminDeleteRole(db))
	// 权限点
	admin.GET("/permissions", requirePermission(db, "user:manage"), adminListPermissions(db))
	admin.POST("/permissions", requirePermission(db, "user:manage"), adminCreatePermission(db))
	admin.DELETE("/permissions/:id", requirePermission(db, "user:manage"), adminDeletePermission(db))
	// 用户角色
	admin.GET("/users/:id/roles", requirePermission(db, "user:manage"), adminGetUserRoles(db))
	admin.PUT("/users/:id/roles", requirePermission(db, "user:manage"), adminSetUserRoles(db))
	// 商品
	admin.GET("/products", requirePermission(db, "product:manage"), adminListProducts(db))
	admin.POST("/products", requirePermission(db, "product:manage"), adminCreateProduct(db))
	admin.POST("/products/upload", requirePermission(db, "product:manage"), uploadProductImage())
	admin.PUT("/products/:id", requirePermission(db, "product:manage"), adminUpdateProduct(db))
	admin.DELETE("/products/:id", requirePermission(db, "product:manage"), adminDeleteProduct(db))
	admin.PUT("/products/:id/featured", requirePermission(db, "product:manage"), adminToggleFeatured(db))
	admin.POST("/products/:id/skus", requirePermission(db, "product:manage"), adminCreateSku(db))
	admin.DELETE("/skus/:id", requirePermission(db, "product:manage"), adminDeleteSku(db))
	admin.PUT("/skus/:id", requirePermission(db, "product:manage"), adminUpdateSku(db))
	admin.GET("/products/:id/skus", requirePermission(db, "product:manage"), adminListSkus(db))
	// 分类
	admin.GET("/categories", requirePermission(db, "category:manage"), adminListCategories(db))
	admin.POST("/categories", requirePermission(db, "category:manage"), adminCreateCategory(db))
	admin.PUT("/categories/:id", requirePermission(db, "category:manage"), adminUpdateCategory(db))
	admin.DELETE("/categories/:id", requirePermission(db, "category:manage"), adminDeleteCategory(db))
	// 订单
	admin.GET("/orders", requirePermission(db, "order:manage"), adminListOrders(db))
	admin.GET("/orders/:id", requirePermission(db, "order:manage"), adminGetOrder(db))
	admin.PUT("/orders/:id/status", requirePermission(db, "order:manage"), adminUpdateOrderStatus(db, hub, payer))
	admin.POST("/orders/:id/ship", requirePermission(db, "order:manage"), adminShipOrder(db, hub))
	admin.POST("/orders/:id/logistics", requirePermission(db, "order:manage"), adminAddLogistics(db))
	admin.POST("/orders/:id/aftersale", requirePermission(db, "order:manage"), adminAftersale(db, hub, payer))
	// 优惠券
	admin.GET("/coupons", requirePermission(db, "coupon:manage"), adminListCoupons(db))
	admin.POST("/coupons", requirePermission(db, "coupon:manage"), adminCreateCoupon(db))
	admin.PUT("/coupons/:id", requirePermission(db, "coupon:manage"), adminUpdateCoupon(db))
	admin.DELETE("/coupons/:id", requirePermission(db, "coupon:manage"), adminDeleteCoupon(db))
	// 通知
	admin.POST("/notifications", requirePermission(db, "notification:manage"), adminSendNotification(db, hub))
	// 评价
	admin.GET("/reviews", requirePermission(db, "review:manage"), adminListReviews(db))

	router.GET("/api/health", healthHandler(databaseReady))
	router.GET("/api/categories", listCategories(db, databaseReady))
	router.GET("/api/products/:id", productDetailHandler(db, databaseReady))
	router.GET("/api/products/:id/reviews", listProductReviews(db))
	router.GET("/api/products", productsHandler(db, databaseReady))

	return router, nil
}
