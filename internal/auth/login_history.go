package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	jwt "github.com/appleboy/gin-jwt/v3"
	"github.com/gin-gonic/gin"
	jwtclaims "github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"shop/internal/logx"
	"shop/internal/model"
)

const loginAttemptKey = "shop.auth.loginAttempt"
const authorizedUserIDKey = "shop.auth.userID"
const sessionDigestKey = "shop.auth.sessionDigest"
const revokedSessionKey = "shop.auth.revoked"

// SessionActive checks already signature-verified claims against the same primary DB used by logout.
// Streams call it again before sending data because a connection can outlive its session.
func SessionActive(c *gin.Context, db *gorm.DB, username string) bool {
	if db == nil || username == "" {
		return false
	}
	claims := jwt.ExtractClaims(c)
	expires, err := jwtclaims.MapClaims(claims).GetExpirationTime()
	if err != nil || expires == nil || !time.Now().Before(expires.Time) {
		return false
	}
	key := c.GetString(sessionDigestKey)
	if key == "" {
		// Preserve the fingerprint of existing logout records, including JWTs without a jti.
		encoded, err := json.Marshal(claims)
		if err != nil {
			return false
		}
		digest := sha256.Sum256(encoded)
		key = hex.EncodeToString(digest[:])
		c.Set(sessionDigestKey, key)
	}
	var session struct {
		ID              uint
		PasswordVersion uint64
		Revoked         bool
	}
	revoked := db.Model(&model.LoginRecord{}).Select("1").Where("logout_key = ?", key)
	err = db.WithContext(c.Request.Context()).Model(&model.User{}).
		Select("id, password_version, EXISTS (?) AS revoked", revoked).
		Where("username = ? AND status = ?", username, 1).Take(&session).Error
	if err != nil {
		return false
	}
	version, present := claims["password_version"]
	if present && version != strconv.FormatUint(session.PasswordVersion, 10) || !present && session.PasswordVersion != 0 {
		return false
	}
	if session.Revoked {
		c.Set(revokedSessionKey, true)
		return false
	}
	c.Set(authorizedUserIDKey, session.ID)
	return true
}

// RecordLogout appends an explicit sign-out using only the authenticated session's identity.
func RecordLogout(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		id := c.GetUint(authorizedUserIDKey)
		key := c.GetString(sessionDigestKey)
		if id == 0 || key == "" {
			c.Status(http.StatusUnauthorized)
			return
		}
		claims := jwt.ExtractClaims(c)
		method := "password"
		if claims["amr"] == "sms" {
			method = "sms"
		}
		event := model.LoginRecord{EventType: "logout", LogoutKey: &key, UserID: &id, Method: method, Success: true, HTTPStatus: http.StatusNoContent, IP: c.RemoteIP(), CreatedAt: time.Now().UTC().Truncate(time.Millisecond)}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
		defer cancel()
		result := db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "logout_key"}}, DoNothing: true}).Create(&event)
		if result.Error != nil {
			logx.L().Errorf("failed to persist logout: %v", result.Error)
			c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法撤销登录，请稍后重试"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}

type loginAttempt struct {
	db     *gorm.DB
	method string
	userID *uint
}

// LoginHistory wraps the credential check, after the route's rate limiter.
func LoginHistory(db *gorm.DB, method string) gin.HandlerFunc {
	return func(c *gin.Context) {
		a := &loginAttempt{db: db, method: method}
		c.Set(loginAttemptKey, a)
		c.Next()
		if status := c.Writer.Status(); status >= http.StatusBadRequest {
			if err := a.save(c, status); err != nil {
				logx.L().Errorf("failed to persist rejected login: %v", err)
			}
		}
	}
}

// IdentifyLogin associates a resolved account with the attempt before checking its credentials.
func IdentifyLogin(c *gin.Context, id uint) {
	if value, ok := c.Get(loginAttemptKey); ok && id != 0 {
		value.(*loginAttempt).userID = &id
	}
}

// Commit history before exposing the generated token to a client.
func commitLogin(c *gin.Context) bool {
	value, ok := c.Get(loginAttemptKey)
	if !ok {
		return true
	}
	a := value.(*loginAttempt)
	if err := a.save(c, http.StatusOK); err != nil {
		logx.L().Errorf("failed to persist successful login: %v", err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "登录服务暂不可用，请稍后重试"})
		return false
	}
	return true
}

func (a *loginAttempt) save(c *gin.Context, status int) error {
	if a.db == nil {
		return errors.New("login database unavailable")
	}
	// Finish recording the outcome even if the client has already disconnected.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
	defer cancel()
	db := a.db.WithContext(ctx)
	event := model.LoginRecord{UserID: a.userID, Method: a.method, HTTPStatus: status, Success: status == http.StatusOK, IP: c.RemoteIP(), CreatedAt: time.Now().UTC().Truncate(time.Millisecond)}
	if !event.Success {
		return db.Create(&event).Error
	}
	if a.userID == nil {
		return errors.New("successful login has no resolved account")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		return tx.Model(&model.User{}).Where("id = ? AND (last_login_at IS NULL OR last_login_at <= ?)", *a.userID, event.CreatedAt).
			UpdateColumns(map[string]any{"last_login_at": event.CreatedAt, "last_login_ip": event.IP}).Error
	})
}
