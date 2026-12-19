package api

import (
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"shop/internal/auth"
	"shop/internal/config"
	"shop/internal/database"
	"shop/internal/logx"
	"shop/internal/model"
	"shop/internal/redisx"
)

// Start 启动 Gin API 服务器，监听 :8080（可用 API_PORT 覆盖）。
func Start() {
	runtimeConfig := config.Current()
	if err := logx.Init(); err != nil {
		logx.L().Errorf("日志初始化失败，使用默认配置: %v", err)
	}
	db, err := database.Open()
	databaseReady := err == nil
	if err != nil {
		logx.L().Errorf("mysql unavailable, serving catalog fallback: %v", err)
	} else if migrateErr := migratePricesToCents(db); migrateErr != nil {
		logx.L().Errorf("data migration failed: %v", migrateErr)
		databaseReady = false
	} else if migrateErr := migrateCartLines(db); migrateErr != nil {
		logx.L().Errorf("cart migration failed: %v", migrateErr)
		databaseReady = false
	} else if migrateErr := db.AutoMigrate(&model.Product{}, &model.User{}, &model.LoginMobile{}, &model.LoginRecord{}, &smsChallenge{}, &model.Address{}, &model.Order{}, &model.Notification{}, &model.Category{}, &model.Coupon{}, &model.Role{}, &model.UserRole{}, &model.Permission{}, &model.RolePermission{}, &model.Review{}, &model.UserCoupon{}, &model.CartItem{}, &model.CartState{}, &model.CheckoutRequest{}, &model.ProductSku{}, &model.SupportTicket{}, &model.SupportMessage{}); migrateErr != nil {
		logx.L().Errorf("mysql migration failed: %v", migrateErr)
		databaseReady = false
	} else {
		if err := migrateOrderLifecycle(db); err != nil {
			logx.L().Errorf("order lifecycle migration failed: %v", err)
			return
		}
		var count int64
		db.Model(&model.Product{}).Count(&count)
		if count == 0 {
			if seedErr := db.Create(&model.FallbackProducts).Error; seedErr != nil {
				logx.L().Errorf("product seed failed: %v", seedErr)
			} else {
				logx.L().Infof("seeded %d products", len(model.FallbackProducts))
			}
		}
		var catCount int64
		db.Model(&model.Category{}).Count(&catCount)
		if catCount == 0 {
			if seedErr := db.Create(&model.Categories).Error; seedErr != nil {
				logx.L().Errorf("category seed failed: %v", seedErr)
			} else {
				logx.L().Infof("seeded %d categories", len(model.Categories))
			}
		}
		var couponCount int64
		db.Model(&model.Coupon{}).Count(&couponCount)
		if couponCount == 0 {
			if seedErr := db.Create(&model.Coupons).Error; seedErr != nil {
				logx.L().Errorf("coupon seed failed: %v", seedErr)
			} else {
				logx.L().Infof("seeded %d coupons", len(model.Coupons))
			}
		}
		// 补齐历史优惠券的有效期（新增 start_at/end_at 字段后，旧数据可能为空）
		couponStart, couponEnd := model.DefaultCouponPeriod()
		db.Model(&model.Coupon{}).Where("start_at IS NULL").Update("start_at", couponStart)
		db.Model(&model.Coupon{}).Where("end_at IS NULL").Update("end_at", couponEnd)
		// 种子权限点
		for _, p := range model.SeedPermissions {
			var existing model.Permission
			if db.Where("code = ?", p.Code).First(&existing).Error != nil {
				db.Create(&p)
			}
		}
		// 种子 admin 角色并关联全部权限（含旧 roles.permissions JSON 的迁移）
		var adminRole model.Role
		if db.Where("name = ?", model.RoleAdmin).First(&adminRole).Error != nil {
			adminRole = model.Role{Name: model.RoleAdmin, Description: "超级管理员"}
			db.Create(&adminRole)
		}
		var allPerms []model.Permission
		db.Find(&allPerms)
		// 确保 admin 角色关联全部权限（每权限幂等，新增权限点后重启也会自动补链）
		for _, p := range allPerms {
			var n int64
			db.Model(&model.RolePermission{}).Where("role_id = ? AND permission_id = ?", adminRole.ID, p.ID).Count(&n)
			if n == 0 {
				db.Create(&model.RolePermission{RoleID: adminRole.ID, PermissionID: p.ID})
			}
		}
		var customerRole model.Role
		if db.Where("name = ?", model.RoleCustomer).First(&customerRole).Error != nil {
			db.Create(&model.Role{Name: model.RoleCustomer, Description: "普通用户"})
		}
		// 迁移现有 role='admin' 的用户到 admin 角色
		var legacyAdmins []model.User
		db.Where("role = ?", model.RoleAdmin).Find(&legacyAdmins)
		for _, u := range legacyAdmins {
			var n int64
			db.Model(&model.UserRole{}).Where("user_id = ? AND role_id = ?", u.ID, adminRole.ID).Count(&n)
			if n == 0 {
				db.Create(&model.UserRole{UserID: u.ID, RoleID: adminRole.ID})
			}
		}
	}

	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery(), RequestLogger(), corsMiddleware())
	uploads := router.Group("/uploads", noSniffMiddleware())
	uploads.Static("/", "./uploads")

	jwtMiddleware, err := auth.New(db)
	if err != nil {
		logx.L().Fatalf("auth init failed: %v", err)
	}
	hub := newNotificationHub()
	payer, err := newAlipayPayer()
	payDisabled := ""
	if err != nil {
		logx.L().Warnf("alipay init failed (payment disabled): %v", err)
		payDisabled = "支付配置错误，请联系管理员"
		payer = nil
	} else if payer == nil {
		payDisabled = "支付未配置"
	}
	router.GET("/api/notifications/stream", tokenFromQuery(), jwtMiddleware.MiddlewareFunc(), streamNotifications(hub, db))
	rdsCfg := redisx.ConfigFromEnv()
	rds := redisx.New(rdsCfg)
	if !rds.Available() {
		logx.L().Warnf("redis unavailable at %s, rate limiter falls back to in-memory", rdsCfg.Addr)
	}
	permCache = rds
	catalogCache = rds
	loginLimiter := newFallbackLimiter(rds, "login", time.Minute, 10)
	registerLimiter := newFallbackLimiter(rds, "register", time.Minute, 10)
	router.POST("/api/register", rateLimitMiddleware(registerLimiter), registerHandler(db))
	resetLimiter := newFallbackLimiter(rds, "password-reset", time.Minute, 10)
	router.POST("/api/password/reset", rateLimitMiddleware(resetLimiter), redeemPasswordReset(db))
	router.POST("/api/pay/alipay/notify", handleAlipayNotify(db, payer))
	router.POST("/api/cart/preview", previewCart(db))

	protected := router.Group("/api")
	protected.Use(jwtMiddleware.MiddlewareFunc())
	sms, smsErr := newSMSService(db, runtimeConfig.SMS)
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
	protected.POST("/orders", createOrder(db))
	protected.GET("/orders/:id", getOrder(db))
	protected.POST("/orders/:id/pay", payOrder(db, payer, payDisabled))
	protected.GET("/orders/:id/pay/status", payOrderStatus(db, payer))
	protected.POST("/orders/:id/reviews", submitOrderReviews(db))
	protected.PUT("/orders/:id/status", updateOrderStatus(db, hub, payer))
	protected.POST("/orders/:id/aftersale", applyAftersale(db, hub))
	protected.PUT("/orders/:id/return", submitReturn(db))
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

	if simulatorsEnabled() {
		go startSimulators(db, hub)
	}
	if databaseReady {
		go startOrderExpiry(db, payer, hub)
	}

	port := runtimeConfig.Server.Port
	if port == "" {
		port = "8080"
	}
	if _, err := strconv.Atoi(port); err != nil {
		port = "8080"
	}
	logx.L().Infof("Gin API listening on :%s", port)
	if err := router.Run(":" + port); err != nil {
		logx.L().Errorf("Gin server stopped: %v", err)
	}
}

// corsAllowed 判断来源是否允许跨域访问：空来源（非浏览器）、本机来源始终允许，
// 其余需命中 CORS_ALLOWED_ORIGINS 白名单（逗号分隔）。
func corsAllowed(origin, extra string) bool {
	if origin == "" {
		return true
	}
	if isLocalOrigin(origin) {
		return true
	}
	for _, a := range strings.Split(extra, ",") {
		if a = strings.TrimSpace(a); a != "" && origin == a {
			return true
		}
	}
	return false
}

// isLocalOrigin 判断 origin 是否指向本机：localhost、*.localhost 子域（如 wails.localhost）、127.0.0.1。
func isLocalOrigin(origin string) bool {
	host := origin
	if i := strings.Index(origin, "://"); i >= 0 {
		host = origin[i+3:]
	}
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "127.0.0.1"
}

func corsMiddleware() gin.HandlerFunc {
	extra := config.Current().CORS.AllowedOrigins
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if !corsAllowed(origin, extra) {
			if c.Request.Method == "OPTIONS" {
				c.AbortWithStatus(403)
				return
			}
			c.Next()
			return
		}
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
		}
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	}
}

// noSniffMiddleware 给响应加 X-Content-Type-Options: nosniff，防止浏览器对上传内容做 MIME 嗅探。
func noSniffMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Next()
	}
}
