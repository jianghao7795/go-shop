package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	jwt "github.com/appleboy/gin-jwt/v3"
	"github.com/appleboy/gin-jwt/v3/core"
	"github.com/gin-gonic/gin"
	claims "github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"shop/internal/config"
	"shop/internal/logx"
	"shop/internal/model"
)

type loginIdentity struct {
	Username string
	Version  uint64
	SMS      bool
}

// CompleteSMSLogin issues the same access-token response as a password login after code redemption commits.
func CompleteSMSLogin(c *gin.Context, mw *jwt.GinJWTMiddleware, user model.User) {
	token, err := mw.TokenGenerator(c.Request.Context(), loginIdentity{Username: user.Username, Version: user.PasswordVersion, SMS: true})
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "登录服务暂不可用"})
		return
	}
	c.Set("loginUsername", user.Username)
	mw.LoginResponse(c, token)
}

type loginRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// findUserByLogin 按「用户名或手机号」查找注册用户。
func findUserByLogin(db *gorm.DB, identifier string) (*model.User, error) {
	var user model.User
	err := db.Where("username = ?", identifier).Take(&user).Error
	if err == nil {
		return &user, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	number := strings.TrimSpace(identifier)
	if number == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var matches []model.User
	if err := db.Where("mobile = ?", number).Limit(2).Find(&matches).Error; err != nil {
		return nil, err
	}
	if len(matches) != 1 {
		return nil, gorm.ErrRecordNotFound
	}
	return &matches[0], nil
}

// resolveJWTSecret 返回用于签名的密钥：已配置则原样使用，否则生成随机密钥，
// 避免使用可预测的硬编码默认值（未配置时随机密钥在进程重启后失效）。
func resolveJWTSecret(configured string) string {
	if configured != "" {
		return configured
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// New 构建 JWT 认证中间件：仅校验数据库中的注册用户，数据库不可用时登录一律失败。
func New(db *gorm.DB) (*jwt.GinJWTMiddleware, error) {
	secret := config.Current().JWT.Secret
	if secret == "" {
		logx.L().Warnf("JWT_SECRET 未设置，已生成临时随机密钥（重启后已登录用户需重新登录）")
	}
	return jwt.New(&jwt.GinJWTMiddleware{
		Realm:       "shop",
		Key:         []byte(resolveJWTSecret(secret)),
		Timeout:     24 * time.Hour,
		MaxRefresh:  7 * 24 * time.Hour,
		IdentityKey: "user",
		PayloadFunc: func(data any) claims.MapClaims {
			user, ok := data.(loginIdentity)
			if !ok {
				return claims.MapClaims{}
			}
			payload := claims.MapClaims{"user": user.Username, "password_version": strconv.FormatUint(user.Version, 10)}
			payload["jti"] = rand.Text()
			if user.SMS {
				payload["amr"] = "sms"
			}
			return payload
		},
		Authorizer: func(c *gin.Context, data any) bool {
			username, ok := data.(string)
			return ok && SessionActive(c, db, username)
		},
		Authenticator: func(c *gin.Context) (any, error) {
			var req loginRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				return nil, jwt.ErrMissingLoginValues
			}
			if db == nil {
				return nil, jwt.ErrFailedAuthentication
			}
			user, err := findUserByLogin(db, req.Username)
			if err != nil {
				return nil, jwt.ErrFailedAuthentication
			}
			IdentifyLogin(c, user.ID)
			if user.Status != 1 || bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)) != nil {
				return nil, jwt.ErrFailedAuthentication
			}
			c.Set("loginUsername", user.Username)
			return loginIdentity{Username: user.Username, Version: user.PasswordVersion}, nil
		},
		Unauthorized: func(c *gin.Context, code int, message string) {
			if c.GetBool(revokedSessionKey) {
				c.Header("Cache-Control", "no-store")
				// A retry can acknowledge an already committed logout without entering the handler.
				if c.Request.Method == http.MethodPost && c.FullPath() == "/api/logout" {
					c.Status(http.StatusNoContent)
					return
				}
				code, message = http.StatusUnauthorized, "登录已退出，请重新登录"
			}
			c.JSON(code, gin.H{"code": code, "message": message})
		},
		LoginResponse: func(c *gin.Context, token *core.Token) {
			c.Header("Cache-Control", "no-store")
			if !commitLogin(c) {
				return
			}
			c.JSON(http.StatusOK, gin.H{"username": c.GetString("loginUsername"), "token": token.AccessToken, "expire": time.Unix(token.ExpiresAt, 0).UTC()})
		},
	})
}
