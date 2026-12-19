package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	jwt "github.com/appleboy/gin-jwt/v3"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"shop/internal/auth"
	"shop/internal/config"
	"shop/internal/logx"
)

var smsCodePattern = regexp.MustCompile(`^[0-9]{6}$`)
var smsIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newSMSService(db *gorm.DB, cfg config.SMSConfig) (*smsService, error) {
	if cfg.GatewayURL == "" && cfg.Token == "" && cfg.CodeSecret == "" {
		return nil, nil
	}
	endpoint, err := url.Parse(cfg.GatewayURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || strings.TrimSpace(cfg.Token) == "" || len(cfg.CodeSecret) < 32 {
		return nil, errors.New("SMS requires an HTTPS gateway, a bearer token and a code secret of at least 32 bytes")
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &smsService{db: db, secret: []byte(cfg.CodeSecret), now: time.Now, slots: make(chan struct{}, 32), deliver: func(ctx context.Context, msg smsMessage) error {
		data, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return errors.New("SMS gateway transport failure")
		}
		defer res.Body.Close()
		if res.StatusCode/100 != 2 {
			return fmt.Errorf("SMS gateway status %d", res.StatusCode)
		}
		return nil
	}}, nil
}

// Use the socket peer for SMS quotas. Forwarded headers need an explicit trusted-proxy configuration.
func smsIPLimit(l Limiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !l.Allow(c.RemoteIP()) {
			c.AbortWithStatusJSON(429, gin.H{"message": "请求过于频繁，请稍后重试"})
			return
		}
		c.Next()
	}
}

func registerLoginRoutes(public, protected gin.IRoutes, db *gorm.DB, s *smsService, mw *jwt.GinJWTMiddleware, passwordLimit, sendLimit, verifyLimit Limiter) {
	public.POST("/api/login", rateLimitMiddleware(passwordLimit), auth.LoginHistory(db, "password"), mw.LoginHandler)
	protected.POST("/logout", auth.RecordLogout(db))
	public.POST("/api/login/sms/send", smsIPLimit(sendLimit), s.handler(smsLogin, false, mw))
	public.POST("/api/login/sms/verify", smsIPLimit(verifyLimit), auth.LoginHistory(db, "sms"), s.handler(smsLogin, true, mw))
	protected.POST("/profile/mobile/send", smsIPLimit(sendLimit), s.handler(smsBind, false, mw))
	protected.POST("/profile/mobile/verify", smsIPLimit(verifyLimit), s.handler(smsBind, true, mw))
}

func (s *smsService) handler(purpose string, verify bool, mw *jwt.GinJWTMiddleware) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if s == nil || s.db == nil {
			c.JSON(503, gin.H{"message": "短信服务暂不可用，请使用密码登录"})
			return
		}
		var req smsRequest
		if c.ShouldBindJSON(&req) != nil || !mobileRe.MatchString(req.Mobile) {
			c.JSON(400, gin.H{"message": "请输入正确的 11 位手机号"})
			return
		}
		username := ""
		if purpose == smsBind {
			username = currentUser(c)
			if username == "" || req.Password == "" {
				c.JSON(403, gin.H{"message": "请使用当前密码验证身份"})
				return
			}
		}
		if verify {
			if !smsCodePattern.MatchString(req.Code) || !smsIDPattern.MatchString(req.RequestID) {
				smsRejected(c)
				return
			}
			user, ok, err := s.redeem(c.Request.Context(), purpose, username, req)
			if purpose == smsLogin {
				auth.IdentifyLogin(c, user.ID)
			}
			if err != nil {
				smsHandlerError(c, err)
				return
			}
			if !ok {
				smsRejected(c)
				return
			}
			if purpose == smsBind {
				c.Status(http.StatusNoContent)
				return
			}
			auth.CompleteSMSLogin(c, mw, user)
			return
		}
		// Reserve a bounded delivery slot before the account lookup so gateway latency cannot reveal eligibility.
		select {
		case s.slots <- struct{}{}:
		default:
			c.JSON(503, gin.H{"message": "短信服务繁忙，请稍后重试"})
			return
		}
		msg, issued, err := s.issue(c.Request.Context(), purpose, username, req)
		if err != nil || !issued {
			<-s.slots
		} else {
			go s.dispatch(msg)
		}
		if err != nil {
			smsHandlerError(c, err)
			return
		}
		c.JSON(200, gin.H{"requestId": msg.RequestID, "retryAfter": int(smsCooldown.Seconds()), "message": "如该号码可用，验证码将通过短信送达"})
	}
}

func smsRejected(c *gin.Context) {
	c.JSON(400, gin.H{"message": "验证码无效或已过期，请稍后重新获取"})
}
func smsHandlerError(c *gin.Context, err error) {
	if errors.Is(err, errSMSIneligible) {
		c.JSON(403, gin.H{"message": "当前账号请使用密码登录"})
		return
	}
	var userErr *shopError
	if errors.As(err, &userErr) {
		writeShopError(c, userErr)
		return
	}
	c.JSON(503, gin.H{"message": "短信服务暂不可用，请稍后重试"})
}

func (s *smsService) dispatch(msg smsMessage) {
	defer func() { <-s.slots }()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := s.deliver(ctx, msg); err != nil {
		// A delayed failure must never invalidate a replacement code.
		cleanup, done := context.WithTimeout(context.Background(), 2*time.Second)
		defer done()
		result := s.db.WithContext(cleanup).Model(&smsChallenge{}).Where("mobile = ? AND request_id = ?", msg.Mobile, msg.RequestID).Update("digest", "")
		if result.Error != nil {
			logx.L().Warnf("SMS challenge invalidation failed")
		}
		logx.L().Warnf("SMS gateway delivery failed")
	}
}
