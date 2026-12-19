package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"shop/internal/model"
)

const resetCodeLifetime = 15 * time.Minute

func resetCodeHash(code string) string {
	digest := sha256.Sum256([]byte(code))
	return hex.EncodeToString(digest[:])
}

func passwordResetChanges(hash []byte) map[string]any {
	return map[string]any{"password": string(hash), "reset_code_hash": nil, "reset_code_expires_at": nil, "password_version": gorm.Expr("password_version + 1")}
}

func issuePasswordResetCode(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		id, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil || id == 0 {
			c.JSON(400, gin.H{"message": "无效的用户"})
			return
		}
		var key [24]byte
		if _, err := rand.Read(key[:]); err != nil {
			c.JSON(500, gin.H{"message": "重置码生成失败"})
			return
		}
		code := base64.RawURLEncoding.EncodeToString(key[:])
		expires := time.Now().Add(resetCodeLifetime)
		result := db.WithContext(c.Request.Context()).Model(&model.User{}).Where("id = ? AND status = ?", id, 1).Updates(map[string]any{"reset_code_hash": resetCodeHash(code), "reset_code_expires_at": expires})
		if result.Error != nil {
			c.JSON(500, gin.H{"message": "重置码保存失败"})
			return
		}
		if result.RowsAffected != 1 {
			c.JSON(404, gin.H{"message": "未找到可重置的账号"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"code": code, "expiresAt": expires})
	}
}

func redeemPasswordReset(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var req struct {
			Username string `json:"username"`
			Code     string `json:"code"`
			Password string `json:"password"`
		}
		invalid := gin.H{"message": "账号或重置码无效，或重置码已过期"}
		if c.ShouldBindJSON(&req) != nil {
			c.JSON(400, invalid)
			return
		}
		req.Code = strings.TrimSpace(req.Code)
		if req.Username == "" || len(req.Code) != 32 {
			c.JSON(400, invalid)
			return
		}
		length := utf8.RuneCountInString(req.Password)
		if length < 6 || length > 20 || len(req.Password) > 72 {
			c.JSON(400, gin.H{"message": "新密码须为 6 至 20 个字符，最多 72 字节"})
			return
		}
		// Recheck the code and its deadline in the same write that consumes it.
		valid := func() *gorm.DB {
			return db.WithContext(c.Request.Context()).Model(&model.User{}).Where("username = ? AND status = ? AND reset_code_hash = ? AND reset_code_expires_at > ?", req.Username, 1, resetCodeHash(req.Code), time.Now())
		}
		var user model.User
		if err := valid().Select("id").Take(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(400, invalid)
			} else {
				c.JSON(500, gin.H{"message": "重置服务暂不可用"})
			}
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(500, gin.H{"message": "密码更新失败"})
			return
		}
		result := valid().Where("id = ?", user.ID).Updates(passwordResetChanges(hash))
		if result.Error != nil {
			c.JSON(500, gin.H{"message": "密码更新失败"})
			return
		}
		if result.RowsAffected != 1 {
			c.JSON(400, invalid)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
