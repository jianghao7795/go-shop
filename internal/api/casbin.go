package api

import (
	_ "embed"
	"fmt"
	"net/http"

	jwt "github.com/appleboy/gin-jwt/v3"
	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist/string-adapter"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"shop/internal/logx"
)

//go:embed casbin/model.conf
var adminModel string

//go:embed casbin/policy.csv
var adminPolicy string

func newAdminEnforcer() (*casbin.SyncedEnforcer, error) {
	m, err := model.NewModelFromString(adminModel)
	if err != nil {
		return nil, fmt.Errorf("load admin authorization model: %w", err)
	}
	return casbin.NewSyncedEnforcer(m, stringadapter.NewAdapter(adminPolicy))
}

func authorizeAdmin(db *gorm.DB, enforcer *casbin.SyncedEnforcer) gin.HandlerFunc {
	return func(c *gin.Context) {
		username := currentUser(c)
		if db != nil && username != "" && jwt.ExtractClaims(c)["amr"] != "sms" {
			codes := effectivePermissions(db.WithContext(c.Request.Context()), username)
			// Casbin's expression evaluator expects []any for the in operator.
			perms := make([]any, len(codes))
			for i, code := range codes {
				perms[i] = code
			}
			allowed, err := enforcer.Enforce(perms, c.FullPath(), c.Request.Method)
			if err != nil {
				logx.L().Errorf("admin authorization failed for %s: %v", c.FullPath(), err)
			} else if allowed {
				c.Next()
				return
			}
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "无权限"})
	}
}
