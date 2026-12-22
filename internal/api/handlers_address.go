package api

import (
	"errors"
	"net/http"
	"strconv"

	jwt "github.com/appleboy/gin-jwt/v3"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"shop/internal/model"
)

// currentUser 从 JWT claims 中取出当前登录用户名。
func currentUser(c *gin.Context) string {
	claims := jwt.ExtractClaims(c)
	username, _ := claims["user"].(string)
	return username
}

type addressInput struct {
	Name      string `json:"name" binding:"required"`
	Phone     string `json:"phone" binding:"required"`
	Region    string `json:"region" binding:"required"`
	Detail    string `json:"detail" binding:"required"`
	Tag       string `json:"tag"`
	IsDefault bool   `json:"isDefault"`
}

func listAddresses(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var addrs []model.Address
		if err := db.WithContext(c.Request.Context()).Where("user_id = ?", currentUser(c)).Order("is_default DESC, id DESC").Find(&addrs).Error; err != nil {
			writeAddressError(c, err)
			return
		}
		c.JSON(http.StatusOK, addrs)
	}
}

func writeAddressError(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"message": "地址不存在"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"message": "地址操作失败"})
}

// The user row exists even before the first address. All writers take this lock first.
func withAddressOwner(db *gorm.DB, user string, change func(*gorm.DB) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var owner model.User
		if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("username = ?", user).Take(&owner).Error; err != nil {
			return err
		}
		return change(tx)
	})
}

func clearOtherDefaults(tx *gorm.DB, user string, keep uint) error {
	return tx.Model(&model.Address{}).Where("user_id = ? AND id <> ? AND is_default = ?", user, keep, true).Update("is_default", false).Error
}

func addressID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "无效的地址"})
		return 0, false
	}
	return uint(id), true
}

func createAddress(db *gorm.DB) gin.HandlerFunc { return saveAddress(db, false) }
func updateAddress(db *gorm.DB) gin.HandlerFunc { return saveAddress(db, true) }

func saveAddress(db *gorm.DB, editing bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		var id uint
		if editing {
			var ok bool
			if id, ok = addressID(c); !ok {
				return
			}
		}
		var input addressInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "请填写完整的收货信息"})
			return
		}
		user := currentUser(c)
		var addr model.Address
		err := withAddressOwner(db.WithContext(c.Request.Context()), user, func(tx *gorm.DB) error {
			if editing {
				if err := tx.Where("id = ? AND user_id = ?", id, user).First(&addr).Error; err != nil {
					return err
				}
			}
			if input.IsDefault {
				if err := clearOtherDefaults(tx, user, id); err != nil {
					return err
				}
			}
			addr.UserID = user
			addr.Name, addr.Phone, addr.Region, addr.Detail = input.Name, input.Phone, input.Region, input.Detail
			addr.Tag, addr.IsDefault = input.Tag, input.IsDefault
			if !editing {
				return tx.Create(&addr).Error
			}
			return tx.Model(&addr).Select("Name", "Phone", "Region", "Detail", "Tag", "IsDefault").Updates(&addr).Error
		})
		if err != nil {
			writeAddressError(c, err)
			return
		}
		c.JSON(http.StatusOK, addr)
	}
}

func deleteAddress(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		id, ok := addressID(c)
		if !ok {
			return
		}
		user := currentUser(c)
		err := withAddressOwner(db.WithContext(c.Request.Context()), user, func(tx *gorm.DB) error {
			return tx.Where("id = ? AND user_id = ?", id, user).Delete(&model.Address{}).Error
		})
		if err != nil {
			writeAddressError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "已删除"})
	}
}

func setDefaultAddress(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !dbRequired(c, db) {
			return
		}
		id, ok := addressID(c)
		if !ok {
			return
		}
		user := currentUser(c)
		err := withAddressOwner(db.WithContext(c.Request.Context()), user, func(tx *gorm.DB) error {
			var addr model.Address
			if err := tx.Where("id = ? AND user_id = ?", id, user).First(&addr).Error; err != nil {
				return err
			}
			if err := clearOtherDefaults(tx, user, id); err != nil {
				return err
			}
			if addr.IsDefault {
				return nil
			}
			return tx.Model(&addr).Update("is_default", true).Error
		})
		if err != nil {
			writeAddressError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "已设为默认"})
	}
}
