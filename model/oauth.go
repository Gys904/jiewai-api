package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

const (
	maxGitHubIdentityLength = 20
	maxGoogleIdentityLength = 64
)

var (
	ErrOAuthIdentityTaken  = errors.New("OAuth identity is already linked")
	ErrOAuthBindingChanged = errors.New("OAuth binding no longer matches an enabled user")
	ErrOAuthAttemptInvalid = errors.New("OAuth attempt is invalid, expired, or already used")

	errOAuthIdentityInvalid = errors.New("invalid OAuth provider or identity")
	errOAuthUserLookup      = errors.New("could not look up OAuth user")
	errOAuthUserCreate      = errors.New("could not create OAuth user")
	errOAuthIdentityBind    = errors.New("could not bind OAuth identity")
	errOAuthAttemptStore    = errors.New("could not store OAuth attempt")
	errOAuthAttemptConsume  = errors.New("could not consume OAuth attempt")
)

func oauthIdentityColumn(provider string) (column string, maxLength int) {
	switch provider {
	case "github":
		return "github_id", maxGitHubIdentityLength
	case "google":
		return "google_id", maxGoogleIdentityLength
	default:
		return "", 0
	}
}

func validOAuthIdentity(identity string, maxLength int) bool {
	// OAuth handlers supply canonical values; keep them nonempty and within the column bound.
	return len(identity) > 0 && len(identity) <= maxLength
}

func oauthUserDB(ctx context.Context) *gorm.DB {
	db := credentialDB(DB).WithContext(ctx)
	// Translate on this session only; other user operations keep their existing errors.
	db.Config.TranslateError = true
	return db
}

// FindOAuthUser returns linked users regardless of status: disabled and deleted
// accounts retain their links and must not be mistaken for unclaimed identities.
func FindOAuthUser(ctx context.Context, provider, identity string) (*User, error) {
	column, maxLength := oauthIdentityColumn(provider)
	if !validOAuthIdentity(identity, maxLength) {
		return nil, errOAuthIdentityInvalid
	}
	var user User
	if err := oauthUserDB(ctx).Omit("password").Take(&user, column+" = ?", identity).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, errOAuthUserLookup
	}
	return &user, nil
}

// OAuthBinding captures an enabled user's current link; an empty string denotes NULL.
func OAuthBinding(ctx context.Context, userID int, provider string) (string, error) {
	column, _ := oauthIdentityColumn(provider)
	if column == "" {
		return "", errOAuthIdentityInvalid
	}
	var user User
	if err := oauthUserDB(ctx).Select(column).Take(&user, "id = ? AND status = ?", userID, UserStatusEnabled).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", gorm.ErrRecordNotFound
		}
		return "", errOAuthUserLookup
	}
	binding := user.GitHubId
	if provider == "google" {
		binding = user.GoogleId
	}
	if binding == nil {
		return "", nil
	}
	return *binding, nil
}

// BindOAuthIdentity compares the previous link and the user's status in the
// same statement that writes the replacement. Uniqueness is enforced by the DB.
func BindOAuthIdentity(ctx context.Context, userID int, provider, previous, identity string) error {
	column, maxLength := oauthIdentityColumn(provider)
	if !validOAuthIdentity(identity, maxLength) || len(previous) > maxLength {
		return errOAuthIdentityInvalid
	}
	query := oauthUserDB(ctx).Model(&User{}).Where("id = ? AND status = ?", userID, UserStatusEnabled)
	if previous == "" {
		query = query.Where(column + " IS NULL")
	} else {
		query = query.Where(column+" = ?", previous)
	}
	if previous == identity {
		// A no-op is valid only while the original binding and enabled status still match.
		var user User
		if err := query.Select("id").Take(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrOAuthBindingChanged
			}
			return errOAuthIdentityBind
		}
		return nil
	}
	result := query.Update(column, identity)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrDuplicatedKey) {
			return ErrOAuthIdentityTaken
		}
		return errOAuthIdentityBind
	}
	if result.RowsAffected != 1 {
		return ErrOAuthBindingChanged
	}
	return nil
}

// OAuthAttempt holds temporary OAuth state in the main database. ExpiresAt is
// a Unix timestamp in seconds, so all supported DBs compare the same values.
type OAuthAttempt struct {
	StateHash        string `json:"-" gorm:"type:char(64);not null;primaryKey"`
	BrowserHash      string `json:"-" gorm:"type:char(64);not null"`
	Provider         string `json:"-" gorm:"type:varchar(16);not null"`
	Intent           string `json:"-" gorm:"type:varchar(16);not null"`
	UserID           int    `json:"-" gorm:"not null"`
	SessionID        string `json:"-" gorm:"type:varchar(128);not null"`
	ConfigHash       string `json:"-" gorm:"type:char(64);not null"`
	PreviousIdentity string `json:"-" gorm:"type:varchar(64);not null"`
	PKCEVerifier     string `json:"-" gorm:"type:varchar(128);not null"`
	Nonce            string `json:"-" gorm:"type:varchar(128);not null"`
	ExpiresAt        int64  `json:"-" gorm:"not null;index"`
}

func (OAuthAttempt) TableName() string { return "oauth_attempts" }

func StoreOAuthAttempt(ctx context.Context, attempt *OAuthAttempt) error {
	if attempt == nil {
		return errOAuthAttemptStore
	}
	db := credentialDB(DB).WithContext(ctx)
	if err := db.Where("expires_at <= ?", time.Now().Unix()).Delete(&OAuthAttempt{}).Error; err != nil {
		return errOAuthAttemptStore
	}
	if err := db.Create(attempt).Error; err != nil {
		return errOAuthAttemptStore
	}
	return nil
}

// ConsumeOAuthAttempt returns the stored state only to the request that deletes
// it. Select and delete both check the full scope, including its zero values.
func ConsumeOAuthAttempt(ctx context.Context, scope OAuthAttempt, now time.Time) (OAuthAttempt, error) {
	db := credentialDB(DB).WithContext(ctx)
	withinScope := func() *gorm.DB {
		return db.Where("state_hash = ? AND browser_hash = ? AND provider = ? AND user_id = ? AND session_id = ? AND config_hash = ? AND expires_at > ?",
			scope.StateHash, scope.BrowserHash, scope.Provider, scope.UserID, scope.SessionID, scope.ConfigHash, now.Unix())
	}
	var attempt OAuthAttempt
	if err := withinScope().Take(&attempt).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return OAuthAttempt{}, ErrOAuthAttemptInvalid
		}
		return OAuthAttempt{}, errOAuthAttemptConsume
	}
	result := withinScope().Delete(&OAuthAttempt{})
	if result.Error != nil {
		return OAuthAttempt{}, errOAuthAttemptConsume
	}
	if result.RowsAffected != 1 {
		return OAuthAttempt{}, ErrOAuthAttemptInvalid
	}
	return attempt, nil
}
