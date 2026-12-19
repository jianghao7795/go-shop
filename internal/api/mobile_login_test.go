package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"shop/internal/auth"
	"shop/internal/model"
)

func mobileTestRouter(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	if err := db.AutoMigrate(&model.User{}, &model.LoginRecord{}, &model.LoginMobile{}, &model.UserRole{}, &model.Role{}, &model.RolePermission{}, &model.Permission{}); err != nil {
		t.Fatal(err)
	}
	mw, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/register", registerHandler(db))
	router.POST("/api/login", mw.LoginHandler)
	router.PUT("/profile", mw.MiddlewareFunc(), updateProfile(db))
	router.GET("/me", mw.MiddlewareFunc(), meHandler(db))
	return router
}

func TestMobileRegistrationAndLogin(t *testing.T) {
	router := mobileTestRouter(t, newTestDB(t))
	const username = "mobile-user"
	const password = "login-pass123"
	const first = "13800000001"
	const next = "13800000002"
	register := func(name, number string) int {
		return authTestRequest(t, router, "POST", "/register", "", map[string]string{"username": name, "mobile": number, "password": password}).Code
	}
	if register(username, first) != 200 || register("other-user", first) != 409 || register(first, "") != 409 || register("invalid-phone", "123") != 400 {
		t.Fatal("unexpected registration or uniqueness outcome")
	}
	if register("no-phone", "") != 200 {
		t.Fatal("registration without a mobile failed")
	}
	token := loginTestToken(t, router, first, password)
	me := authTestRequest(t, router, "GET", "/me", token, nil)
	var profile struct{ Username, Mobile string }
	if me.Code != 200 || json.Unmarshal(me.Body.Bytes(), &profile) != nil || profile.Username != username || profile.Mobile != first {
		t.Fatal("mobile login did not resolve the registered account")
	}
	if authTestRequest(t, router, "PUT", "/profile", token, map[string]string{"mobile": next}).Code != 200 {
		t.Fatal("change mobile failed")
	}
	if authTestRequest(t, router, "POST", "/api/login", "", map[string]string{"username": first, "password": password}).Code != http.StatusUnauthorized {
		t.Fatal("old mobile still works")
	}
	loginTestToken(t, router, next, password)
	loginTestToken(t, router, username, password)
	legacy := loginTestToken(t, router, "no-phone", password)
	if authTestRequest(t, router, "PUT", "/profile", legacy, map[string]string{"mobile": first}).Code != 200 {
		t.Fatal("could not bind the released mobile to an existing account")
	}
	loginTestToken(t, router, first, password)
}

func TestMySQLConcurrentMobileRegistration(t *testing.T) {
	db := mysqlCartTestDB(t)
	router := mobileTestRouter(t, db)
	const mobile = "13800000003"
	start := make(chan struct{})
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func(i int) {
			<-start
			res := authTestRequest(t, router, "POST", "/register", "", map[string]string{"username": fmt.Sprintf("mobile-%d", i), "mobile": mobile, "password": "login-pass123"})
			results <- res.Code
		}(i)
	}
	close(start)
	codes := []int{<-results, <-results}
	sort.Ints(codes)
	if codes[0] != 200 || codes[1] != 409 {
		t.Fatalf("unexpected registration statuses %v", codes)
	}
	var count int64
	if err := db.Model(&model.User{}).Where("mobile = ?", mobile).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("unexpected mobile ownership count %d, error %v", count, err)
	}
	loginTestToken(t, router, mobile, "login-pass123")
}
