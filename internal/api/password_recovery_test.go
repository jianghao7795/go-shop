package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"shop/internal/auth"
	"shop/internal/model"
)

func seedLoginUser(t *testing.T, db *gorm.DB, username, password string) model.User {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{Username: username, Password: string(hash), Status: 1}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	return user
}

func authTestRequest(t *testing.T, router http.Handler, method, path, token string, body map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	return res
}

func loginTestToken(t *testing.T, router http.Handler, username, password string) string {
	t.Helper()
	res := authTestRequest(t, router, "POST", "/api/login", "", map[string]string{"username": username, "password": password})
	var login struct {
		Token  string
		Expire time.Time
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &login) != nil || login.Token == "" || !login.Expire.After(time.Now()) {
		t.Fatalf("invalid login response, status %d", res.Code)
	}
	return login.Token
}

func TestPasswordRecoveryAndSessionRevocation(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&model.User{}, &model.LoginRecord{}); err != nil {
		t.Fatal(err)
	}
	user := seedLoginUser(t, db, "recover-user", "old-pass123")
	mw, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/api/login", mw.LoginHandler)
	router.GET("/session", mw.MiddlewareFunc(), func(c *gin.Context) {
		if currentUser(c) != user.Username {
			c.Status(403)
			return
		}
		c.Status(200)
	})
	router.POST("/redeem", redeemPasswordReset(db))
	// Code issuance is exercised directly here. The application mounts it under user:manage.
	router.POST("/issue/:id", issuePasswordResetCode(db))
	issue := func() string {
		t.Helper()
		res := authTestRequest(t, router, "POST", fmt.Sprintf("/issue/%d", user.ID), "", nil)
		var data struct {
			Code      string
			ExpiresAt time.Time
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &data) != nil || data.Code == "" || !data.ExpiresAt.After(time.Now()) {
			t.Fatal("issue failed", res.Code)
		}
		return data.Code
	}
	redeem := func(username, code string) int {
		return authTestRequest(t, router, "POST", "/redeem", "", map[string]string{"username": username, "code": code, "password": "new-pass456"}).Code
	}
	oldToken := loginTestToken(t, router, user.Username, "old-pass123")
	if authTestRequest(t, router, "GET", "/session", oldToken, nil).Code != 200 {
		t.Fatal("fresh session rejected")
	}
	replaced, expired := issue(), issue()
	if redeem(user.Username, replaced) != 400 {
		t.Fatal("superseded code accepted")
	}
	if err := db.Model(&user).Update("reset_code_expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	if redeem(user.Username, expired) != 400 {
		t.Fatal("expired code accepted")
	}
	code := issue()
	if redeem("other-user", code) != 400 {
		t.Fatal("code accepted for another user")
	}
	if redeem(user.Username, code) != 204 || redeem(user.Username, code) != 400 {
		t.Fatal("code must be redeemable exactly once")
	}
	if authTestRequest(t, router, "GET", "/session", oldToken, nil).Code < 400 {
		t.Fatal("old session survived reset")
	}
	if authTestRequest(t, router, "POST", "/api/login", "", map[string]string{"username": user.Username, "password": "old-pass123"}).Code < 400 {
		t.Fatal("old password accepted")
	}
	fresh := loginTestToken(t, router, user.Username, "new-pass456")
	if authTestRequest(t, router, "GET", "/session", fresh, nil).Code != 200 {
		t.Fatal("new session rejected")
	}
}
