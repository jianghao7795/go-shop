package auth

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strconv"
	"time"

	jwt "github.com/appleboy/gin-jwt/v2"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"shop/internal/config"
	"shop/internal/logx"
	"shop/internal/model"
)

type loginRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// authIdentity 是认证通过后写入 JWT 的身份信息。
type authIdentity struct {
	Username string
}

// findUserByLogin 按「用户名或手机号」查找注册用户。
func findUserByLogin(db *gorm.DB, identifier string) (*model.User, error) {
	var user model.User
	if err := db.Where("username = ?", identifier).First(&user).Error; err == nil {
		return &user, nil
	}
	if err := db.Where("mobile = ?", identifier).First(&user).Error; err == nil {
		return &user, nil
	}
	return nil, gorm.ErrRecordNotFound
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
		PayloadFunc: func(data any) jwt.MapClaims {
			switch ident := data.(type) {
			case authIdentity:
				return jwt.MapClaims{"user": ident.Username}
			case string: // 兼容测试用 TokenGenerator(username) 直接以用户名生成 token
				return jwt.MapClaims{"user": ident}
			}
			return jwt.MapClaims{}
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
			if bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)) != nil {
				return nil, jwt.ErrFailedAuthentication
			}
			return authIdentity{Username: user.Username}, nil
		},
		Unauthorized: func(c *gin.Context, code int, message string) {
			c.JSON(code, gin.H{"code": code, "message": message})
		},
		LoginResponse: func(c *gin.Context, code int, token string, expire time.Time) {
			c.JSON(http.StatusOK, gin.H{"token": token, "expire": expire})
		},
	})
}
