package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"shop/internal/model"
)

const (
	smsLogin    = "login"
	smsBind     = "bind"
	smsTTL      = 5 * time.Minute
	smsCooldown = time.Minute
	smsPause    = 15 * time.Minute
)

var errSMSIneligible = errors.New("SMS unavailable for account")

// One row serializes issuance, failure counts and redemption across all replicas and purposes.
type smsChallenge struct {
	Mobile       string `gorm:"primaryKey;size:20"`
	UserID       uint
	Purpose      string `gorm:"size:8"`
	RequestID    string `gorm:"size:32"`
	Digest       string `gorm:"size:64"`
	Expires      int64
	NextSend     int64
	DailyReset   int64 `gorm:"index"`
	Sends        int
	Failures     int
	BlockedUntil int64
}

func (smsChallenge) TableName() string { return "shop_sms_challenges" }

type smsRequest struct {
	Mobile    string `json:"mobile"`
	Password  string `json:"password"`
	RequestID string `json:"requestId"`
	Code      string `json:"code"`
}

type smsMessage struct {
	Mobile    string `json:"mobile"`
	Purpose   string `json:"purpose"`
	RequestID string `json:"requestId"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expiresIn"`
}

type smsService struct {
	db      *gorm.DB
	secret  []byte
	now     func() time.Time
	deliver func(context.Context, smsMessage) error
	slots   chan struct{}
}

func (s *smsService) digest(user model.User, msg smsMessage) string {
	mac := hmac.New(sha256.New, s.secret)
	fmt.Fprintf(mac, "%d/%d/%d/%s/%s/%s/%s", user.ID, user.MobileVersion, user.PasswordVersion, msg.Purpose, msg.Mobile, msg.RequestID, msg.Code)
	return hex.EncodeToString(mac.Sum(nil))
}

// Recheck account status, phone ownership and current privileges both on send and on redemption.
func smsAccount(tx *gorm.DB, purpose, username string, req smsRequest) (model.User, error) {
	var u model.User
	query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("status = ?", 1)
	if purpose == smsLogin {
		var matches []model.User
		if err := query.Where("mobile = ? AND mobile_verified = ?", req.Mobile, true).Limit(2).Find(&matches).Error; err != nil {
			return u, err
		}
		if len(matches) != 1 {
			return u, errSMSIneligible
		}
		u = matches[0]
	} else {
		if err := query.Where("username = ?", username).Take(&u).Error; err != nil {
			return u, err
		}
		if bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(req.Password)) != nil {
			return u, &shopError{403, "当前密码不正确"}
		}
		var taken int64
		if err := tx.Model(&model.User{}).Where("id <> ? AND (mobile = ? OR username = ?)", u.ID, req.Mobile, req.Mobile).Count(&taken).Error; err != nil {
			return u, err
		}
		if taken > 0 {
			return u, &shopError{409, "该号码已被其他账号使用"}
		}
		return u, nil
	}
	var privileged int64
	err := tx.Model(&model.UserRole{}).Joins("JOIN shop_roles r ON r.id = shop_user_roles.role_id").
		Joins("LEFT JOIN shop_role_permissions rp ON rp.role_id = r.id").
		Joins("LEFT JOIN shop_permissions p ON p.id = rp.permission_id").
		Where("shop_user_roles.user_id = ? AND (r.name = ? OR p.code LIKE ?)", u.ID, model.RoleAdmin, "%:manage").Count(&privileged).Error
	if err != nil {
		return u, err
	}
	if privileged > 0 {
		return u, errSMSIneligible
	}
	return u, nil
}

// A suppressed public send still gets an opaque request ID and the same HTTP response.
func (s *smsService) issue(ctx context.Context, purpose, username string, req smsRequest) (smsMessage, bool, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return smsMessage{}, false, err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return smsMessage{}, false, err
	}
	msg := smsMessage{Mobile: req.Mobile, Purpose: purpose, RequestID: hex.EncodeToString(id[:]), Code: fmt.Sprintf("%06d", n), ExpiresIn: int(smsTTL.Seconds())}
	issued := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		u, err := smsAccount(tx, purpose, username, req)
		if purpose == smsLogin && errors.Is(err, errSMSIneligible) {
			return nil
		}
		if err != nil {
			return err
		}
		seed := smsChallenge{Mobile: req.Mobile}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		var ch smsChallenge
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("mobile = ?", req.Mobile).Take(&ch).Error; err != nil {
			return err
		}
		now := s.now()
		if ch.DailyReset <= now.Unix() {
			ch.DailyReset = now.Add(24 * time.Hour).Unix()
			ch.Sends = 0
		}
		if ch.NextSend > now.Unix() || ch.BlockedUntil > now.Unix() || ch.Sends >= 10 {
			return nil
		}
		if ch.BlockedUntil != 0 {
			ch.BlockedUntil = 0
			ch.Failures = 0
		}
		ch.UserID, ch.RequestID, ch.Purpose = u.ID, msg.RequestID, purpose
		ch.Digest, ch.Expires = s.digest(u, msg), now.Add(smsTTL).Unix()
		ch.NextSend = now.Add(smsCooldown).Unix()
		ch.Sends++
		issued = true
		return tx.Save(&ch).Error
	})
	return msg, issued, err
}

func (s *smsService) redeem(ctx context.Context, purpose, username string, req smsRequest) (model.User, bool, error) {
	var user model.User
	accepted := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		u, err := smsAccount(tx, purpose, username, req)
		if errors.Is(err, errSMSIneligible) {
			return nil
		}
		if err != nil {
			return err
		}
		user = u
		var ch smsChallenge
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("mobile = ?", req.Mobile).Take(&ch).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		now := s.now()
		if ch.UserID != u.ID || ch.Purpose != purpose || ch.RequestID != req.RequestID || ch.Digest == "" || ch.Expires <= now.Unix() || ch.BlockedUntil > now.Unix() {
			return nil
		}
		digest := s.digest(u, smsMessage{Mobile: req.Mobile, Purpose: purpose, RequestID: req.RequestID, Code: req.Code})
		if !hmac.Equal([]byte(ch.Digest), []byte(digest)) {
			ch.Failures++
			if ch.Failures >= 5 {
				ch.Digest = ""
				ch.BlockedUntil = now.Add(smsPause).Unix()
			}
			// Commit the failed attempt even though the HTTP request will be rejected.
			return tx.Save(&ch).Error
		}
		if purpose == smsBind {
			if err := changeLoginMobile(tx, &u, req.Mobile, true); err != nil {
				return err
			}
		}
		accepted = true
		ch.Digest = ""
		ch.Failures = 0
		return tx.Save(&ch).Error
	})
	return user, accepted, err
}
