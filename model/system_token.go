package model

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type SystemToken struct {
	Id          string `json:"id" gorm:"type:char(64);primaryKey"`
	UserId      int    `json:"-" gorm:"index;not null"`
	Token       string `json:"token" gorm:"type:char(64);not null"`
	CreatedTime int64  `json:"created_time" gorm:"not null"`
}

func systemTokenID(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func credentialDB(db *gorm.DB) *gorm.DB {
	// SQL statements and their errors can include the full credential.
	return db.Session(&gorm.Session{Logger: gormlogger.Discard})
}

func GetSystemTokens(userID int) ([]SystemToken, error) {
	tokens := make([]SystemToken, 0)
	err := credentialDB(DB).Where("user_id = ?", userID).Order("created_time DESC, id DESC").Find(&tokens).Error
	return tokens, err
}

func CreateSystemToken(userID int) (SystemToken, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return SystemToken{}, err
	}
	return createSystemToken(DB, userID, hex.EncodeToString(secret[:]))
}

// createSystemToken also accepts an explicitly configured initial root value
// and uses the caller's transaction when one is supplied.
func createSystemToken(db *gorm.DB, userID int, value string) (SystemToken, error) {
	token := SystemToken{
		Id:          systemTokenID(value),
		UserId:      userID,
		Token:       value,
		CreatedTime: time.Now().Unix(),
	}
	err := credentialDB(db).Create(&token).Error
	return token, err
}

func DeleteSystemToken(userID int, id string) error {
	return credentialDB(DB).Where("id = ? AND user_id = ?", id, userID).Delete(&SystemToken{}).Error
}

// IsSystemTokenID checks the shape of an ID. A raw token has the same shape
// as an ID, so a client-provided path also needs an ownership lookup.
func IsSystemTokenID(id string) bool {
	if len(id) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// FindSystemTokenID returns the stored, non-secret ID owned by userID.
func FindSystemTokenID(ctx context.Context, userID int, id string) string {
	if DB == nil || userID <= 0 || !IsSystemTokenID(id) {
		return ""
	}
	var token SystemToken
	if err := credentialDB(DB).WithContext(ctx).Select("id").Where("user_id = ? AND id = ?", userID, id).Take(&token).Error; err != nil {
		return ""
	}
	return token.Id
}

func ValidateAccessToken(token string) (*User, string) {
	token = strings.TrimPrefix(token, "Bearer ")
	if token == "" {
		return nil, ""
	}
	db := credentialDB(DB)
	id := systemTokenID(token)
	owner := db.Model(&SystemToken{}).Select("user_id").Where("id = ?", id)
	var user User
	if err := db.Select("id", "username", "role", "status").
		Where("id = (?) AND status <> ?", owner, UserStatusDeleted).
		Take(&user).Error; err != nil {
		return nil, ""
	}
	return &user, id
}
