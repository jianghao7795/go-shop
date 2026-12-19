package api

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"shop/internal/auth"
	"shop/internal/model"
)

// TestSSEPushEndToEnd 走真实的 JWT 中间件 + SSE handler，验证服务器能主动把通知推给订阅者。
func TestSSEPushEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db := newTestDB(t)
	if err := db.AutoMigrate(&model.User{}, &model.LoginRecord{}); err != nil {
		t.Fatal(err)
	}
	seedLoginUser(t, db, "admin", "test-password")
	authMW, err := auth.New(db)
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	hub := newNotificationHub()
	r := gin.New()
	r.POST("/api/login", authMW.LoginHandler)
	r.POST("/api/logout", authMW.MiddlewareFunc(), auth.RecordLogout(db))
	token := loginTestToken(t, r, "admin", "test-password")
	r.GET("/api/notifications/stream", tokenFromQuery(), authMW.MiddlewareFunc(), streamNotifications(hub, db))

	srv := httptest.NewServer(r)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/notifications/stream?token="+token, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer resp.Body.Close()

	// 连接建立后再广播，模拟服务器主动推送。
	time.Sleep(100 * time.Millisecond)
	notify(nil, hub, "admin", model.NotificationTypeCoupon, "测试推送", "服务器主动推送的内容", "")

	reader := bufio.NewReader(resp.Body)
	deadline := time.Now().Add(2 * time.Second)
	var gotData string
	for time.Now().Before(deadline) {
		line, err := reader.ReadString('\n')
		if err != nil {
			break
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			gotData = strings.TrimPrefix(line, "data:")
			break
		}
	}
	if gotData == "" {
		t.Fatal("did not receive SSE notification data")
	}
	if !strings.Contains(gotData, "测试推送") {
		t.Fatalf("unexpected data %q", gotData)
	}
	if r := authTestRequest(t, r, "POST", "/api/logout", token, nil); r.Code != http.StatusNoContent {
		t.Fatalf("logout returned %d", r.Code)
	}
	notify(nil, hub, "admin", model.NotificationTypeCoupon, "退出后", "测试通知", "")
	rest, err := io.ReadAll(reader)
	if err != nil || strings.TrimSpace(string(rest)) != "" {
		t.Fatalf("stream did not close cleanly after logout: err=%v data=%q", err, rest)
	}
}
