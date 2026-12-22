package api

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"shop/internal/config"
	"shop/internal/database"
	"shop/internal/logx"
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
	} else if err := MigrateDatabase(db); err != nil {
		logx.L().Errorf("database migration failed, serving catalog fallback: %v", err)
		databaseReady = false
		db = nil
	}
	gin.SetMode(gin.ReleaseMode)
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
	rdsCfg := redisx.ConfigFromEnv()
	rds := redisx.New(rdsCfg)
	if !rds.Available() {
		logx.L().Warnf("redis unavailable at %s, rate limiter falls back to in-memory", rdsCfg.Addr)
	}
	permCache = rds
	catalogCache = rds
	router, err := newRouter(db, databaseReady, hub, payer, payDisabled, rds, runtimeConfig.SMS)
	if err != nil {
		logx.L().Errorf("auth init failed: %v", err)
		return
	}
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
