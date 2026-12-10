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
	"jiewai-api/common/random"
)

const legacySystemTokenPrefix = "legacy-"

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

func legacySystemTokenID(token string) string {
	return legacySystemTokenPrefix + systemTokenID(token)
}

func systemTokenDB() *gorm.DB {
	// These statements can contain the full value used for clipboard access.
	return DB.Session(&gorm.Session{Logger: gormlogger.Discard})
}

func GetSystemTokens(userID int) ([]SystemToken, error) {
	db := systemTokenDB()
	tokens := make([]SystemToken, 0)
	if err := db.Where("user_id = ?", userID).Order("created_time DESC, id DESC").Find(&tokens).Error; err != nil {
		return nil, err
	}
	var user User
	if err := db.Select("access_token").Take(&user, userID).Error; err != nil {
		return nil, err
	}
	if user.AccessToken != "" {
		tokens = append(tokens, SystemToken{
			Id:    legacySystemTokenID(user.AccessToken),
			Token: user.AccessToken,
		})
	}
	return tokens, nil
}

func CreateSystemToken(userID int) (SystemToken, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return SystemToken{}, err
	}
	value := hex.EncodeToString(secret[:])
	token := SystemToken{
		Id:          systemTokenID(value),
		UserId:      userID,
		Token:       value,
		CreatedTime: time.Now().Unix(),
	}
	err := systemTokenDB().Create(&token).Error
	return token, err
}

func DeleteSystemToken(userID int, id string) error {
	db := systemTokenDB()
	if !strings.HasPrefix(id, legacySystemTokenPrefix) {
		return db.Where("id = ? AND user_id = ?", id, userID).Delete(&SystemToken{}).Error
	}

	var user User
	if err := db.Select("access_token").Take(&user, userID).Error; err != nil {
		return err
	}
	if user.AccessToken == "" || id != legacySystemTokenID(user.AccessToken) {
		return nil
	}
	// The legacy endpoint can rotate its token while a delete dialog is open.
	return db.Model(&User{}).Where("id = ? AND access_token = ?", userID, user.AccessToken).
		UpdateColumn("access_token", nil).Error
}

func RotateLegacySystemToken(userID int) (string, error) {
	value := random.GetUUID()
	result := systemTokenDB().Model(&User{}).Where("id = ? AND status = ?", userID, UserStatusEnabled).
		UpdateColumn("access_token", value)
	if result.Error != nil {
		return "", result.Error
	}
	if result.RowsAffected == 0 {
		return "", gorm.ErrRecordNotFound
	}
	return value, nil
}

// IsSystemTokenID checks the shape of an ID. A raw token has the same shape
// as a modern ID, so a client-provided path also needs an ownership lookup.
func IsSystemTokenID(id string) bool {
	digest := strings.TrimPrefix(id, legacySystemTokenPrefix)
	if len(digest) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// FindSystemTokenID returns the stored, non-secret ID owned by userID.
func FindSystemTokenID(ctx context.Context, userID int, id string) string {
	if DB == nil || userID <= 0 || !IsSystemTokenID(id) {
		return ""
	}
	db := systemTokenDB().WithContext(ctx)
	if strings.HasPrefix(id, legacySystemTokenPrefix) {
		var user User
		if err := db.Select("access_token").Take(&user, userID).Error; err == nil && user.AccessToken != "" {
			if storedID := legacySystemTokenID(user.AccessToken); storedID == id {
				return storedID
			}
		}
		return ""
	}
	var token SystemToken
	if err := db.Select("id").Where("user_id = ? AND id = ?", userID, id).Take(&token).Error; err != nil {
		return ""
	}
	return token.Id
}

func ValidateAccessToken(token string) (*User, string) {
	token = strings.TrimPrefix(token, "Bearer ")
	if token == "" {
		return nil, ""
	}
	db := systemTokenDB()
	id := systemTokenID(token)
	owner := db.Model(&SystemToken{}).Select("user_id").Where("id = ?", id)
	var user User
	// Derive a legacy ID from the stored token even if the database's
	// comparison permits a different spelling of the supplied value.
	if err := db.Select("id, username, role, status, CASE WHEN access_token = ? THEN access_token ELSE '' END AS access_token", token).
		Where("(access_token = ? OR id = (?)) AND status <> ?", token, owner, UserStatusDeleted).
		Take(&user).Error; err != nil {
		return nil, ""
	}
	if user.AccessToken != "" {
		id = legacySystemTokenID(user.AccessToken)
		user.AccessToken = ""
	}
	return &user, id
}
