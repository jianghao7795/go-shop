package model

import "time"

// LoginRecord identifies accounts by their database ID, including when they signed in by phone.
type LoginRecord struct {
	ID         uint64    `gorm:"primaryKey"`
	EventType  string    `gorm:"size:16;not null;default:login"`
	LogoutKey  *string   `json:"-" gorm:"type:char(64);uniqueIndex"`
	UserID     *uint     `gorm:"index:idx_login_user_time,priority:1"`
	Method     string    `gorm:"size:16;not null"`
	Success    bool      `gorm:"not null"`
	HTTPStatus int       `gorm:"type:smallint;not null"`
	IP         string    `gorm:"size:45;not null"`
	CreatedAt  time.Time `gorm:"not null;index:idx_login_user_time,priority:2"`
}

func (LoginRecord) TableName() string { return "shop_login_records" }
