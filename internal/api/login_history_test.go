package api

import (
	"encoding/json"
	"errors"
	"testing"

	"gorm.io/gorm"
	"shop/internal/model"
)

func TestMySQLLoginHistory(t *testing.T) {
	db := mysqlCartTestDB(t)
	f := newSMSFixture(t, db)
	token := loginTestToken(t, f.router, f.user.Username, smsTestPassword)
	loginTestToken(t, f.router, smsTestMobile, smsTestPassword)
	badPassword := func(name string) {
		t.Helper()
		res := authTestRequest(t, f.router, "POST", "/api/login", "", map[string]string{"username": name, "password": "incorrect"})
		if res.Code != 401 {
			t.Fatalf("wrong-password response %d", res.Code)
		}
	}
	badPassword(f.user.Username)
	badPassword("missing-user")
	f.enroll(t, token, smsTestMobile)
	message := f.issued(t, smsLogin, "", smsTestMobile)
	if r := f.verify(t, smsLogin, "", message); r.Code != 200 {
		t.Fatalf("SMS login %d", r.Code)
	}
	if r := f.verify(t, smsLogin, "", message); r.Code != 400 {
		t.Fatalf("replay %d", r.Code)
	}
	var rows []model.LoginRecord
	if err := db.Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	want := []struct {
		method string
		status int
		known  bool
	}{{"password", 200, true}, {"password", 200, true}, {"password", 401, true}, {"password", 401, false}, {"sms", 200, true}, {"sms", 400, true}}
	if len(rows) != len(want) {
		t.Fatalf("history contains %d rows, want %d", len(rows), len(want))
	}
	for i, record := range rows {
		w := want[i]
		if record.Method != w.method || record.Success != (w.status == 200) || record.HTTPStatus != w.status || (record.UserID != nil) != w.known || (record.UserID != nil && *record.UserID != f.user.ID) || record.IP != "192.0.2.1" || record.CreatedAt.IsZero() {
			t.Fatalf("unexpected login record %d: %+v", i, record)
		}
	}
	var account model.User
	if err := db.First(&account, f.user.ID).Error; err != nil {
		t.Fatal(err)
	}
	if account.LastLoginAt == nil || !account.LastLoginAt.Equal(rows[4].CreatedAt) || account.LastLoginIP != rows[4].IP {
		t.Fatal("last successful login differs from history")
	}
	t.Log("MySQL stored three successful logins and three rejected attempts for six credential submissions")
}

func TestMySQLLogoutHistory(t *testing.T) {
	db := mysqlCartTestDB(t)
	// Start with a populated copy of the previous login record schema.
	if err := db.Exec("CREATE TABLE shop_login_records (id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED, method VARCHAR(16) NOT NULL, success BOOLEAN NOT NULL, http_status SMALLINT NOT NULL, ip VARCHAR(45) NOT NULL, created_at DATETIME(3) NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO shop_login_records(method,success,http_status,ip,created_at) VALUES ('password',0,401,'192.0.2.2',CURRENT_TIMESTAMP(3))").Error; err != nil {
		t.Fatal(err)
	}
	f := newSMSFixture(t, db)
	var legacy model.LoginRecord
	if err := db.First(&legacy).Error; err != nil || legacy.EventType != "login" || legacy.LogoutKey != nil || legacy.HTTPStatus != 401 {
		t.Fatalf("legacy migration failed: %v", err)
	}
	if res := authTestRequest(t, f.router, "POST", "/api/logout", "", nil); res.Code != 401 {
		t.Fatalf("anonymous logout returned %d", res.Code)
	}
	first := loginTestToken(t, f.router, f.user.Username, smsTestPassword)
	second := loginTestToken(t, f.router, smsTestMobile, smsTestPassword)
	if first == second {
		t.Fatal("independent password logins shared an access token")
	}
	f.enroll(t, first, smsTestMobile)
	res := f.verify(t, smsLogin, "", f.issued(t, smsLogin, "", smsTestMobile))
	var sms struct{ Token string }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &sms) != nil || sms.Token == "" {
		t.Fatal("SMS login failed")
	}
	var before model.User
	if err := db.First(&before, f.user.ID).Error; err != nil || before.LastLoginAt == nil {
		t.Fatal("missing login snapshot", err)
	}
	const copies = 8
	start := make(chan struct{})
	statuses := make(chan int, copies)
	for i := 0; i < copies; i++ {
		go func() { <-start; statuses <- authTestRequest(t, f.router, "POST", "/api/logout", first, nil).Code }()
	}
	close(start)
	for i := 0; i < copies; i++ {
		if status := <-statuses; status != 204 {
			t.Errorf("concurrent logout returned %d", status)
		}
	}
	if r := authTestRequest(t, f.router, "GET", "/api/me", first, nil); r.Code != 401 {
		t.Fatalf("revoked password session returned %d", r.Code)
	}
	if r := authTestRequest(t, f.router, "POST", "/api/logout", first, nil); r.Code != 204 {
		t.Fatalf("logout retry returned %d", r.Code)
	}
	for _, token := range []string{second, sms.Token} {
		if r := authTestRequest(t, f.router, "GET", "/api/me", token, nil); r.Code != 200 {
			t.Fatalf("independent session returned %d", r.Code)
		}
		if r := authTestRequest(t, f.router, "POST", "/api/logout", token, nil); r.Code != 204 {
			t.Fatal("logout", r.Code)
		}
		if r := authTestRequest(t, f.router, "GET", "/api/me", token, nil); r.Code != 401 {
			t.Fatalf("revoked session returned %d", r.Code)
		}
	}
	var events []model.LoginRecord
	if err := db.Where("event_type = ?", "logout").Order("id").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("got %d logout events for 3 sessions", len(events))
	}
	for i, e := range events {
		want := "password"
		if i == 2 {
			want = "sms"
		}
		if e.UserID == nil || *e.UserID != f.user.ID || e.Method != want || e.LogoutKey == nil || len(*e.LogoutKey) != 64 || !e.Success || e.HTTPStatus != 204 || e.IP != "192.0.2.1" || e.CreatedAt.IsZero() {
			t.Fatalf("incomplete logout event %d", i)
		}
	}
	var after model.User
	if err := db.First(&after, f.user.ID).Error; err != nil || after.LastLoginAt == nil || !before.LastLoginAt.Equal(*after.LastLoginAt) || before.LastLoginIP != after.LastLoginIP {
		t.Fatal("logout changed last successful login", err)
	}
	t.Log("8 submissions for one session produced 1 logout row; 3 separate sessions produced 3 rows")
}

func TestLoginHistoryRollsBackBeforeTokenResponse(t *testing.T) {
	db := newTestDB(t)
	f := newSMSFixture(t, db)
	// Force only the account snapshot update to fail. The event table remains writable.
	if err := db.Callback().Update().Before("gorm:update").Register("test:fail_login_snapshot", func(tx *gorm.DB) {
		if tx.Statement.Table == "shop_users" {
			tx.AddError(errors.New("snapshot unavailable"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	res := authTestRequest(t, f.router, "POST", "/api/login", "", map[string]string{"username": f.user.Username, "password": smsTestPassword})
	var reply struct{ Token string }
	if res.Code != 503 || json.Unmarshal(res.Body.Bytes(), &reply) != nil || reply.Token != "" {
		t.Fatal("session issued without successful history commit")
	}
	var records []model.LoginRecord
	if err := db.Find(&records).Error; err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Success || records[0].HTTPStatus != 503 {
		t.Fatal("rollback did not leave exactly one failed attempt")
	}
}
