package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"shop/internal/auth"
	"shop/internal/model"
)

const smsTestMobile = "13800009001"
const smsTestPassword = "test-pass123"

type smsFixture struct {
	service   *smsService
	router    *gin.Engine
	user      model.User
	now       time.Time
	delivered chan smsMessage
}

func newSMSFixture(t *testing.T, db *gorm.DB) *smsFixture {
	t.Helper()
	if err := db.AutoMigrate(&model.User{}, &model.LoginMobile{}, &model.LoginRecord{}, &smsChallenge{}, &model.Role{}, &model.UserRole{}, &model.RolePermission{}, &model.Permission{}); err != nil {
		t.Fatal(err)
	}
	f := &smsFixture{router: gin.New(), now: time.Now().UTC(), delivered: make(chan smsMessage, 8)}
	f.user = seedLoginUser(t, db, "sms-user", smsTestPassword)
	if err := db.Model(&f.user).Update("mobile", smsTestMobile).Error; err != nil {
		t.Fatal(err)
	}
	f.service = &smsService{db: db, secret: []byte(strings.Repeat("s", 32)), now: func() time.Time { return f.now }, slots: make(chan struct{}, 4), deliver: func(_ context.Context, msg smsMessage) error { f.delivered <- msg; return nil }}
	mw, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	protected := f.router.Group("/api", mw.MiddlewareFunc())
	protected.GET("/me", meHandler(db))
	protected.PUT("/profile", updateProfile(db))
	protected.GET("/admin-check", requirePermission(db, "user:manage"), func(c *gin.Context) { c.Status(200) })
	registerLoginRoutes(f.router, protected, db, f.service, mw, newRateLimiter(time.Hour, 100), newRateLimiter(time.Hour, 100), newRateLimiter(time.Hour, 100))
	return f
}

func (f *smsFixture) send(t *testing.T, purpose, token, phone string) (string, *httptest.ResponseRecorder) {
	t.Helper()
	path := "/api/login/sms/send"
	body := map[string]string{"mobile": phone}
	if purpose == smsBind {
		path = "/api/profile/mobile/send"
		body["password"] = smsTestPassword
	}
	res := authTestRequest(t, f.router, "POST", path, token, body)
	var reply struct {
		RequestID  string
		RetryAfter int
		Code       string
		Message    string
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &reply) != nil || !smsIDPattern.MatchString(reply.RequestID) || reply.RetryAfter != 60 || reply.Code != "" || reply.Message == "" {
		t.Fatalf("invalid public send response, status %d", res.Code)
	}
	return reply.RequestID, res
}
func (f *smsFixture) issued(t *testing.T, purpose, token, phone string) smsMessage {
	t.Helper()
	id, _ := f.send(t, purpose, token, phone)
	select {
	case msg := <-f.delivered:
		if msg.RequestID != id || msg.Mobile != phone || msg.Purpose != purpose || !smsCodePattern.MatchString(msg.Code) || msg.ExpiresIn != 300 {
			t.Fatal("delivery did not match request")
		}
		return msg
	case <-time.After(2 * time.Second):
		t.Fatal("expected gateway delivery")
		return smsMessage{}
	}
}
func (f *smsFixture) verify(t *testing.T, purpose, token string, msg smsMessage) *httptest.ResponseRecorder {
	t.Helper()
	path := "/api/login/sms/verify"
	body := map[string]string{"mobile": msg.Mobile, "requestId": msg.RequestID, "code": msg.Code}
	if purpose == smsBind {
		path = "/api/profile/mobile/verify"
		body["password"] = smsTestPassword
	}
	return authTestRequest(t, f.router, "POST", path, token, body)
}
func (f *smsFixture) enroll(t *testing.T, token, phone string) {
	t.Helper()
	msg := f.issued(t, smsBind, token, phone)
	if res := f.verify(t, smsBind, token, msg); res.Code != 204 {
		t.Fatal("enrollment", res.Code)
	}
	f.now = f.now.Add(smsCooldown)
}

func TestSMSLoginEnrollmentAndPhoneChange(t *testing.T) {
	f := newSMSFixture(t, newTestDB(t))
	token := loginTestToken(t, f.router, smsTestMobile, smsTestPassword)
	legacyID, legacy := f.send(t, smsLogin, "", smsTestMobile)
	otherID, unknown := f.send(t, smsLogin, "", "13800009099")
	if strings.ReplaceAll(legacy.Body.String(), legacyID, "") != strings.ReplaceAll(unknown.Body.String(), otherID, "") || len(f.delivered) != 0 {
		t.Fatal("ineligible sends disclosed account status")
	}
	bind := f.issued(t, smsBind, token, smsTestMobile)
	if f.verify(t, smsLogin, "", bind).Code != 400 {
		t.Fatal("binding code accepted for login")
	}
	wrongPassword := map[string]string{"mobile": bind.Mobile, "requestId": bind.RequestID, "code": bind.Code, "password": "incorrect"}
	if authTestRequest(t, f.router, "POST", "/api/profile/mobile/verify", token, wrongPassword).Code != 403 {
		t.Fatal("binding without current password")
	}
	if f.verify(t, smsBind, token, bind).Code != 204 {
		t.Fatal("binding failed")
	}
	f.now = f.now.Add(smsCooldown)
	msg := f.issued(t, smsLogin, "", smsTestMobile)
	res := f.verify(t, smsLogin, "", msg)
	var login struct {
		Username, Token string
		Expire          time.Time
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &login) != nil || login.Username != f.user.Username || login.Token == "" || !login.Expire.After(time.Now()) || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid SMS session")
	}
	if authTestRequest(t, f.router, "GET", "/api/me", login.Token, nil).Code != 200 || f.verify(t, smsLogin, "", msg).Code != 400 {
		t.Fatal("session or single-use check failed")
	}
	f.now = f.now.Add(smsCooldown)
	old := f.issued(t, smsLogin, "", smsTestMobile)
	next := "13800009002"
	if authTestRequest(t, f.router, "PUT", "/api/profile", login.Token, map[string]string{"mobile": next}).Code != 409 {
		t.Fatal("direct replacement of verified number")
	}
	f.enroll(t, token, next)
	if f.verify(t, smsLogin, "", old).Code != 400 {
		t.Fatal("code followed old number")
	}
	loginTestToken(t, f.router, next, smsTestPassword)
	if f.verify(t, smsLogin, "", f.issued(t, smsLogin, "", next)).Code != 200 {
		t.Fatal("new phone login failed")
	}
}

func TestSMSResendFailuresExpiryAndRecovery(t *testing.T) {
	f := newSMSFixture(t, newTestDB(t))
	token := loginTestToken(t, f.router, f.user.Username, smsTestPassword)
	f.enroll(t, token, smsTestMobile)
	msg := f.issued(t, smsLogin, "", smsTestMobile)
	bad := func(m smsMessage) {
		t.Helper()
		if m.Code == "000000" {
			m.Code = "000001"
		} else {
			m.Code = "000000"
		}
		if f.verify(t, smsLogin, "", m).Code != 400 {
			t.Fatal("invalid code accepted")
		}
	}
	for i := 0; i < 4; i++ {
		bad(msg)
	}
	if _, issued, err := f.service.issue(context.Background(), smsLogin, "", smsRequest{Mobile: smsTestMobile}); err != nil || issued {
		t.Fatal("cooldown failed", err)
	}
	f.now = f.now.Add(smsCooldown)
	replacement := f.issued(t, smsLogin, "", smsTestMobile)
	if f.verify(t, smsLogin, "", msg).Code != 400 {
		t.Fatal("old request accepted after resend")
	}
	bad(replacement)
	if f.verify(t, smsLogin, "", replacement).Code != 400 {
		t.Fatal("correct code accepted during lockout")
	}
	f.now = f.now.Add(smsPause - time.Second)
	if _, issued, err := f.service.issue(context.Background(), smsLogin, "", smsRequest{Mobile: smsTestMobile}); err != nil || issued {
		t.Fatal("pause shortened by resend", err)
	}
	loginTestToken(t, f.router, f.user.Username, smsTestPassword)
	f.now = f.now.Add(time.Second)
	expired := f.issued(t, smsLogin, "", smsTestMobile)
	f.now = f.now.Add(smsTTL)
	if f.verify(t, smsLogin, "", expired).Code != 400 {
		t.Fatal("expired code accepted")
	}
	if f.verify(t, smsLogin, "", f.issued(t, smsLogin, "", smsTestMobile)).Code != 200 {
		t.Fatal("login did not recover")
	}
}

func TestSMSAdministratorAndGatewayOutage(t *testing.T) {
	f := newSMSFixture(t, newTestDB(t))
	token := loginTestToken(t, f.router, f.user.Username, smsTestPassword)
	f.enroll(t, token, smsTestMobile)
	msg := f.issued(t, smsLogin, "", smsTestMobile)
	role := model.Role{Name: model.RoleAdmin}
	db := f.service.db
	if err := db.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.UserRole{UserID: f.user.ID, RoleID: role.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if f.verify(t, smsLogin, "", msg).Code != 400 {
		t.Fatal("administrator accepted after privilege change")
	}
	if _, issued, err := f.service.issue(context.Background(), smsLogin, "", smsRequest{Mobile: smsTestMobile}); err != nil || issued {
		t.Fatal("SMS issued for administrator", err)
	}
	// Exercise the failure callback synchronously while preserving the real dispatch cleanup path.
	f.service.deliver = func(context.Context, smsMessage) error { return errors.New("gateway unavailable") }
	f.service.slots <- struct{}{}
	f.service.dispatch(msg)
	var ch smsChallenge
	if err := db.Where("mobile = ?", msg.Mobile).Take(&ch).Error; err != nil || ch.Digest != "" {
		t.Fatal("gateway failure kept challenge live", err)
	}
	loginTestToken(t, f.router, smsTestMobile, smsTestPassword)
}

func TestMySQLSMSConcurrentRedemption(t *testing.T) {
	f := newSMSFixture(t, mysqlCartTestDB(t))
	token := loginTestToken(t, f.router, f.user.Username, smsTestPassword)
	f.enroll(t, token, smsTestMobile)
	msg := f.issued(t, smsLogin, "", smsTestMobile)
	const requests = 8
	start := make(chan struct{})
	results := make(chan int, requests)
	for i := 0; i < requests; i++ {
		go func() { <-start; results <- f.verify(t, smsLogin, "", msg).Code }()
	}
	close(start)
	success := 0
	for i := 0; i < requests; i++ {
		switch status := <-results; status {
		case 200:
			success++
		case 400:
		default:
			t.Errorf("unexpected response %d", status)
		}
	}
	if success != 1 {
		t.Errorf("successful concurrent logins = %d", success)
	}
	var totals, successes int64
	if err := f.service.db.Model(&model.LoginRecord{}).Where("method = ?", "sms").Count(&totals).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.service.db.Model(&model.LoginRecord{}).Where("method = ? AND success = ?", "sms", true).Count(&successes).Error; err != nil {
		t.Fatal(err)
	}
	if totals != requests || successes != 1 {
		t.Fatalf("concurrent SMS history: %d attempts, %d successes", totals, successes)
	}
}
