package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"shop/internal/model"
)

var (
	mobileRe = regexp.MustCompile(`^1[3-9]\d{9}$`)
	emailRe  = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// profileUpdate 是「编辑个人资料」请求体，四个字段均可空。
type profileUpdate struct {
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
	Mobile   string `json:"mobile"`
	Email    string `json:"email"`
}

// validateProfile 校验资料更新请求，合法返回空字符串，否则返回错误提示。
func validateProfile(p profileUpdate) string {
	if len([]rune(strings.TrimSpace(p.Nickname))) > 64 {
		return "昵称不能超过 64 个字符"
	}
	if len(p.Avatar) > 255 {
		return "头像过长"
	}
	if p.Mobile != "" && !mobileRe.MatchString(p.Mobile) {
		return "手机号格式不正确"
	}
	if p.Email != "" && !emailRe.MatchString(p.Email) {
		return "邮箱格式不正确"
	}
	return ""
}

// Acquire one database key across concurrent registrations and profile updates.
// Existing users may predate these keys, so check their saved identifiers too.
func reserveLoginMobile(tx *gorm.DB, number, username string) error {
	if number == "" {
		return nil
	}
	key := model.LoginMobile{Mobile: number, Username: username}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&key).Error; err != nil {
		return err
	}
	var owner model.LoginMobile
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("mobile = ?", number).Take(&owner).Error; err != nil {
		return err
	}
	conflict := &shopError{http.StatusConflict, "该号码已被其他账号使用"}
	if owner.Username != username {
		return conflict
	}
	var count int64
	if err := tx.Model(&model.User{}).Where("(mobile = ? OR username = ?) AND username <> ?", number, number, username).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return conflict
	}
	return nil
}

func registerHandler(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Username string `json:"username" binding:"required"`
			Password string `json:"password" binding:"required"`
			Mobile   string `json:"mobile"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "用户名和密码不能为空"})
			return
		}
		if db == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"message": "数据库不可用，无法注册"})
			return
		}
		req.Mobile = strings.TrimSpace(req.Mobile)
		if req.Mobile != "" && !mobileRe.MatchString(req.Mobile) {
			c.JSON(400, gin.H{"message": "请输入正确的 11 位手机号"})
			return
		}
		var count int64
		if err := db.Model(&model.User{}).Where("username = ?", req.Username).Count(&count).Error; err != nil {
			writeShopError(c, err)
			return
		}
		if count > 0 {
			c.JSON(http.StatusConflict, gin.H{"message": "用户名已存在"})
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "密码加密失败"})
			return
		}
		err = db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
			// Phone-shaped usernames share the same login namespace as mobile numbers.
			numbers := []string{req.Mobile}
			if mobileRe.MatchString(req.Username) && req.Username != req.Mobile {
				numbers = append(numbers, req.Username)
				sort.Strings(numbers)
			}
			for _, number := range numbers {
				if err := reserveLoginMobile(tx, number, req.Username); err != nil {
					return err
				}
			}
			return tx.Create(&model.User{Username: req.Username, Password: string(hash), Mobile: req.Mobile}).Error
		})
		if err != nil {
			writeShopError(c, err)
			return
		}
		// 注册即送新人券（券模板中的第一张）。
		var newCoupon model.Coupon
		if db.Order("id ASC").First(&newCoupon).Error == nil {
			db.Create(&model.UserCoupon{UserID: req.Username, CouponID: newCoupon.ID, Status: model.UserCouponStatusUnused})
		}
		c.JSON(http.StatusOK, gin.H{"message": "注册成功", "username": req.Username})
	}
}

// adminResetPassword 管理员重置用户密码。
func adminResetPassword(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "非法用户 ID"})
			return
		}
		var req struct {
			Password string `json:"password" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "密码不能为空"})
			return
		}
		if len(req.Password) < 6 || len(req.Password) > 20 {
			c.JSON(http.StatusBadRequest, gin.H{"message": "密码长度需为 6-20 位"})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		if err := db.First(&model.User{}, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "用户不存在"})
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "密码加密失败"})
			return
		}
		if err := db.Model(&model.User{}).Where("id = ?", id).Updates(passwordResetChanges(hash)).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "重置失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "密码已重置"})
	}
}

// profileJSON 把用户模型转成对外返回的个人资料。
func profileJSON(user model.User, perms []string) gin.H {
	return gin.H{
		"id":             user.ID,
		"username":       user.Username,
		"nickname":       user.Nickname,
		"avatar":         user.Avatar,
		"mobile":         user.Mobile,
		"mobileVerified": user.MobileVerified,
		"email":          user.Email,
		"permissions":    perms,
	}
}

// meHandler 返回当前登录用户的完整资料。
func meHandler(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var user model.User
		if err := db.Where("username = ?", currentUser(c)).First(&user).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"message": "用户不存在"})
			return
		}
		c.JSON(http.StatusOK, profileJSON(user, effectivePermissions(db, currentUser(c))))
	}
}

// updateProfile 更新当前登录用户的资料（昵称/头像/手机号/邮箱）。
func updateProfile(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req profileUpdate
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请求格式错误"})
			return
		}
		req.Mobile = strings.TrimSpace(req.Mobile)
		if msg := validateProfile(req); msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"message": msg})
			return
		}
		if !dbRequired(c, db) {
			return
		}
		username := currentUser(c)
		err := db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
			var before model.User
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("username = ?", username).First(&before).Error; err != nil {
				return err
			}
			if req.Mobile != before.Mobile {
				if before.MobileVerified {
					return &shopError{http.StatusConflict, "请通过短信验证更换已验证的手机号"}
				}
				if err := changeLoginMobile(tx, &before, req.Mobile, false); err != nil {
					return err
				}
			}
			updates := model.User{Nickname: req.Nickname, Avatar: req.Avatar, Email: req.Email}
			return tx.Model(&before).Select("Nickname", "Avatar", "Email").Updates(updates).Error
		})
		if err != nil {
			writeShopError(c, err)
			return
		}
		var user model.User
		if err := db.Where("username = ?", username).First(&user).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "读取失败，请稍后重试"})
			return
		}
		c.JSON(http.StatusOK, profileJSON(user, effectivePermissions(db, username)))
	}
}

// The caller holds the user row lock. Rotating the version invalidates every outstanding code for this user.
func changeLoginMobile(tx *gorm.DB, user *model.User, mobile string, verified bool) error {
	if err := reserveLoginMobile(tx, mobile, user.Username); err != nil {
		return err
	}
	if user.Mobile != "" && user.Mobile != mobile && user.Mobile != user.Username {
		if err := tx.Where("mobile = ? AND username = ?", user.Mobile, user.Username).Delete(&model.LoginMobile{}).Error; err != nil {
			return err
		}
	}
	return tx.Model(user).Updates(map[string]any{"mobile": mobile, "mobile_verified": verified, "mobile_version": gorm.Expr("mobile_version + 1")}).Error
}

// saveImage 校验并保存上传图片到 dir，返回可访问的相对 URL；失败时已写好响应并返回 false。
func saveImage(c *gin.Context, dir, urlPrefix string) (string, bool) {
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请选择图片文件"})
		return "", false
	}
	ext := strings.ToLower(filepath.Ext(file.Filename))
	allowed := map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true}
	if !allowed[ext] {
		c.JSON(http.StatusBadRequest, gin.H{"message": "仅支持 jpg/png/gif/webp 图片"})
		return "", false
	}
	if file.Size > 2<<20 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "图片不能超过 2MB"})
		return "", false
	}
	// 嗅探真实内容类型，防止把任意文件改名成图片上传。
	src, err := file.Open()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "读取文件失败"})
		return "", false
	}
	buf := make([]byte, 512)
	n, _ := src.Read(buf)
	src.Close()
	if ct := http.DetectContentType(buf[:n]); ct != "image/jpeg" && ct != "image/png" && ct != "image/gif" && ct != "image/webp" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "图片内容无效"})
		return "", false
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "保存失败"})
		return "", false
	}
	filename := fmt.Sprintf("%d%s", time.Now().UnixNano(), ext)
	if err := c.SaveUploadedFile(file, filepath.Join(dir, filename)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "保存失败"})
		return "", false
	}
	return urlPrefix + filename, true
}

// uploadAvatar 处理头像上传，保存到 uploads/avatars/ 并返回可访问的路径。
func uploadAvatar() gin.HandlerFunc {
	return func(c *gin.Context) {
		if url, ok := saveImage(c, "uploads/avatars", "/uploads/avatars/"); ok {
			c.JSON(http.StatusOK, gin.H{"url": url})
		}
	}
}

// uploadProductImage 处理商品详情图片上传，保存到 uploads/products/。
func uploadProductImage() gin.HandlerFunc {
	return func(c *gin.Context) {
		if url, ok := saveImage(c, "uploads/products", "/uploads/products/"); ok {
			c.JSON(http.StatusOK, gin.H{"url": url})
		}
	}
}

// uploadPathRe 匹配 HTML 中 /uploads/ 开头的文件路径。
var uploadPathRe = regexp.MustCompile(`/uploads/[^\s"'<>]+`)

// extractUploadPaths 从 HTML 中提取 /uploads/ 开头的文件路径。
func extractUploadPaths(html string) []string {
	return uploadPathRe.FindAllString(html, -1)
}

// deleteUploadedFiles 删除 HTML 中引用的上传文件（忽略错误）。
func deleteUploadedFiles(html string) {
	for _, p := range extractUploadPaths(html) {
		os.Remove(strings.TrimPrefix(p, "/"))
	}
}
