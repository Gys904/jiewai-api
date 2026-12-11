package model

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/blacklist"
	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	"jiewai-api/common/random"
)

const (
	RoleGuestUser  = 0
	RoleCommonUser = 1
	RoleAdminUser  = 10
	RoleRootUser   = 100
)

const (
	UserStatusEnabled  = 1 // don't use 0, 0 is the default value!
	UserStatusDisabled = 2 // also don't use 0
	UserStatusDeleted  = 3
)

// User if you add sensitive fields, don't forget to clean them in setupLogin function.
// Otherwise, the sensitive information will be saved on local storage in plain text!
type User struct {
	Id               int          `json:"id"`
	Username         string       `json:"username" gorm:"unique;index" validate:"max=12"`
	Password         string       `json:"password" gorm:"not null;" validate:"min=8,max=20"`
	DisplayName      string       `json:"display_name" gorm:"index" validate:"max=20"`
	Role             int          `json:"role" gorm:"type:int;default:1"`   // admin, util
	Status           int          `json:"status" gorm:"type:int;default:1"` // enabled, disabled
	Email            string       `json:"email" gorm:"index" validate:"max=50"`
	GitHubId         string       `json:"github_id" gorm:"column:github_id;index"`
	WeChatId         string       `json:"wechat_id" gorm:"column:wechat_id;index"`
	LarkId           string       `json:"lark_id" gorm:"column:lark_id;index"`
	OidcId           string       `json:"oidc_id" gorm:"column:oidc_id;index"`
	VerificationCode string       `json:"verification_code" gorm:"-:all"`                                    // this field is only for Email verification, don't save it to database!
	AccessToken      string       `json:"access_token" gorm:"type:char(32);column:access_token;uniqueIndex"` // this token is for system management
	Balance          money.Amount `json:"balance" gorm:"type:bigint;not null;default:0"`
	SpentAmount      money.Amount `json:"spent_amount" gorm:"type:bigint;not null;default:0"`
	RequestCount     int          `json:"request_count" gorm:"type:int;default:0;"` // request number
	Group            string       `json:"group" gorm:"type:varchar(32);default:'default'"`
	AffCode          string       `json:"aff_code" gorm:"type:varchar(32);column:aff_code;uniqueIndex"`
	InviterId        int          `json:"inviter_id" gorm:"type:int;column:inviter_id;index"`
}

func GetMaxUserId() int {
	var user User
	DB.Last(&user)
	return user.Id
}

func GetAllUsers(startIdx int, num int, order string) (users []*User, err error) {
	query := DB.Limit(num).Offset(startIdx).Omit("password").Where("status != ?", UserStatusDeleted)

	switch order {
	case "balance":
		query = query.Order("balance desc")
	case "spent_amount":
		query = query.Order("spent_amount desc")
	case "request_count":
		query = query.Order("request_count desc")
	default:
		query = query.Order("id desc")
	}

	err = query.Find(&users).Error
	return users, err
}

func SearchUsers(keyword string) (users []*User, err error) {
	if !common.UsingPostgreSQL {
		err = DB.Omit("password").Where("id = ? or username LIKE ? or email LIKE ? or display_name LIKE ?", keyword, keyword+"%", keyword+"%", keyword+"%").Find(&users).Error
	} else {
		err = DB.Omit("password").Where("username LIKE ? or email LIKE ? or display_name LIKE ?", keyword+"%", keyword+"%", keyword+"%").Find(&users).Error
	}
	return users, err
}

func GetUserById(id int, selectAll bool) (*User, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	user := User{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(&user, "id = ?", id).Error
	} else {
		err = DB.Omit("password", "access_token").First(&user, "id = ?", id).Error
	}
	return &user, err
}

func GetUserIdByAffCode(affCode string) (int, error) {
	if affCode == "" {
		return 0, errors.New("affCode 为空！")
	}
	var user User
	err := DB.Select("id").First(&user, "aff_code = ?", affCode).Error
	return user.Id, err
}

func DeleteUserById(id int) (err error) {
	if id == 0 {
		return errors.New("id 为空！")
	}
	user := User{Id: id}
	return user.Delete()
}

func (user *User) Insert(ctx context.Context, inviterId int) error {
	var err error
	if user.Password != "" {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	signupBonus, inviterBonus, inviteeBonus, _, _ := config.LedgerOptions()
	user.Balance = signupBonus
	user.SpentAmount = 0
	user.RequestCount = 0
	user.AccessToken = random.GetUUID()
	user.AffCode = random.GetRandomString(4)
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		if signupBonus <= 0 {
			return nil
		}
		var err error
		user.Balance, err = readUserBalance(tx, user.Id)
		return err
	})
	if err != nil {
		return err
	}
	if signupBonus > 0 {
		before, after := money.Amount(0), user.Balance
		RecordAmountLog(ctx, &Log{
			UserId:       user.Id,
			Type:         LogTypeSystem,
			Event:        "signup_bonus",
			Content:      fmt.Sprintf("新用户注册赠送 %s", common.LogAmount(signupBonus)),
			Amount:       after,
			AmountBefore: &before,
			AmountAfter:  &after,
		})
	}
	if inviterId != 0 {
		if inviteeBonus > 0 {
			bonusLog := &Log{
				UserId:  user.Id,
				Type:    LogTypeSystem,
				Event:   "invitee_bonus",
				Content: fmt.Sprintf("使用邀请码赠送 %s", common.LogAmount(inviteeBonus)),
			}
			if err := CreditUserWithLog(ctx, inviteeBonus, bonusLog); err != nil {
				logger.Error(ctx, "failed to credit invitee bonus: "+err.Error())
			} else {
				user.Balance = *bonusLog.AmountAfter
			}
		}
		if inviterBonus > 0 {
			if err := CreditUserWithLog(ctx, inviterBonus, &Log{
				UserId:  inviterId,
				Type:    LogTypeSystem,
				Event:   "inviter_bonus",
				Content: fmt.Sprintf("邀请用户赠送 %s", common.LogAmount(inviterBonus)),
			}); err != nil {
				logger.Error(ctx, "failed to credit inviter bonus: "+err.Error())
			}
		}
	}
	// create default token
	cleanToken := Token{
		UserId:         user.Id,
		Name:           "default",
		Key:            random.GenerateKey(),
		CreatedTime:    helper.GetTimestamp(),
		AccessedTime:   helper.GetTimestamp(),
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}
	if err := cleanToken.Insert(); err != nil {
		// do not block
		logger.SysError(fmt.Sprintf("create default token for user %d failed: %s", user.Id, err.Error()))
	}
	return nil
}

func (user *User) Update(updatePassword bool) error {
	if err := user.hashUpdatePassword(updatePassword); err != nil {
		return err
	}
	if err := user.updateProfile(DB); err != nil {
		return err
	}
	user.updateBlacklist()
	return nil
}

func (user *User) updateProfile(db *gorm.DB) error {
	// A profile snapshot may predate a revocation or a wallet transaction.
	return db.Model(user).Omit("access_token", "balance", "spent_amount", "request_count").Updates(user).Error
}

// UpdateAsAdmin sets the balance only when supplied and returns the committed balances for auditing.
func (user *User) UpdateAsAdmin(updatePassword bool, balance *money.Amount) (previousBalance, persistedBalance money.Amount, err error) {
	if err = user.hashUpdatePassword(updatePassword); err != nil {
		return 0, 0, err
	}
	if balance == nil {
		err = user.updateProfile(DB)
	} else {
		requestedBalance := *balance
		err = walletTransaction(DB, func(tx *gorm.DB) error {
			var err error
			previousBalance, err = readUserBalance(lockWalletRow(tx), user.Id)
			if err != nil {
				return err
			}
			if _, err := money.Sub(requestedBalance, previousBalance); err != nil {
				return err
			}
			if err := checkRelayRefundHeadroom(tx, user.Id, 0, requestedBalance); err != nil {
				return err
			}
			if err := user.updateProfile(tx); err != nil {
				return err
			}
			// Update the column directly so an explicit zero is written.
			result := tx.Model(&User{}).Where("id = ?", user.Id).Update("balance", requestedBalance)
			if result.Error != nil {
				return result.Error
			}
			if requestedBalance != previousBalance {
				if err := requireWalletWrite(result); err != nil {
					return err
				}
			}
			persistedBalance, err = readUserBalance(tx, user.Id)
			if err != nil {
				return err
			}
			if _, err := money.Sub(persistedBalance, previousBalance); err != nil {
				return err
			}
			if persistedBalance != requestedBalance {
				return checkRelayRefundHeadroom(tx, user.Id, 0, persistedBalance)
			}
			return nil
		})
	}
	if err != nil {
		return 0, 0, err
	}
	if balance != nil {
		user.Balance = persistedBalance
	}
	user.updateBlacklist()
	return previousBalance, persistedBalance, nil
}

func (user *User) hashUpdatePassword(updatePassword bool) error {
	if !updatePassword {
		return nil
	}
	var err error
	user.Password, err = common.Password2Hash(user.Password)
	return err
}

func (user *User) updateBlacklist() {
	if user.Status == UserStatusDisabled {
		blacklist.BanUser(user.Id)
	} else if user.Status == UserStatusEnabled {
		blacklist.UnbanUser(user.Id)
	}
}

func (user *User) Delete() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	user.Username = fmt.Sprintf("deleted_%s", random.GetUUID())
	user.Status = UserStatusDeleted
	if err := DB.Model(user).Select("username", "status").Updates(user).Error; err != nil {
		return err
	}
	blacklist.BanUser(user.Id)
	return nil
}

// ValidateAndFill check password & user status
func (user *User) ValidateAndFill() (err error) {
	// When querying with struct, GORM will only query with non-zero fields,
	// that means if your field’s value is 0, '', false or other zero values,
	// it won’t be used to build query conditions
	password := user.Password
	if user.Username == "" || password == "" {
		return errors.New("用户名或密码为空")
	}
	err = DB.Where("username = ?", user.Username).First(user).Error
	if err != nil {
		// we must make sure check username firstly
		// consider this case: a malicious user set his username as other's email
		err := DB.Where("email = ?", user.Username).First(user).Error
		if err != nil {
			return errors.New("用户名或密码错误，或用户已被封禁")
		}
	}
	okay := common.ValidatePasswordAndHash(password, user.Password)
	if !okay || user.Status != UserStatusEnabled {
		return errors.New("用户名或密码错误，或用户已被封禁")
	}
	return nil
}

func (user *User) FillUserById() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	DB.Where(User{Id: user.Id}).First(user)
	return nil
}

func (user *User) FillUserByEmail() error {
	if user.Email == "" {
		return errors.New("email 为空！")
	}
	DB.Where(User{Email: user.Email}).First(user)
	return nil
}

func (user *User) FillUserByGitHubId() error {
	if user.GitHubId == "" {
		return errors.New("GitHub id 为空！")
	}
	DB.Where(User{GitHubId: user.GitHubId}).First(user)
	return nil
}

func (user *User) FillUserByLarkId() error {
	if user.LarkId == "" {
		return errors.New("lark id 为空！")
	}
	DB.Where(User{LarkId: user.LarkId}).First(user)
	return nil
}

func (user *User) FillUserByOidcId() error {
	if user.OidcId == "" {
		return errors.New("oidc id 为空！")
	}
	DB.Where(User{OidcId: user.OidcId}).First(user)
	return nil
}

func (user *User) FillUserByWeChatId() error {
	if user.WeChatId == "" {
		return errors.New("WeChat id 为空！")
	}
	DB.Where(User{WeChatId: user.WeChatId}).First(user)
	return nil
}

func (user *User) FillUserByUsername() error {
	if user.Username == "" {
		return errors.New("username 为空！")
	}
	DB.Where(User{Username: user.Username}).First(user)
	return nil
}

func IsEmailAlreadyTaken(email string) bool {
	return DB.Where("email = ?", email).Find(&User{}).RowsAffected == 1
}

func IsWeChatIdAlreadyTaken(wechatId string) bool {
	return DB.Where("wechat_id = ?", wechatId).Find(&User{}).RowsAffected == 1
}

func IsGitHubIdAlreadyTaken(githubId string) bool {
	return DB.Where("github_id = ?", githubId).Find(&User{}).RowsAffected == 1
}

func IsLarkIdAlreadyTaken(githubId string) bool {
	return DB.Where("lark_id = ?", githubId).Find(&User{}).RowsAffected == 1
}

func IsOidcIdAlreadyTaken(oidcId string) bool {
	return DB.Where("oidc_id = ?", oidcId).Find(&User{}).RowsAffected == 1
}

func IsUsernameAlreadyTaken(username string) bool {
	return DB.Where("username = ?", username).Find(&User{}).RowsAffected == 1
}

func ResetUserPasswordByEmail(email string, password string) error {
	if email == "" || password == "" {
		return errors.New("邮箱地址或密码为空！")
	}
	hashedPassword, err := common.Password2Hash(password)
	if err != nil {
		return err
	}
	err = DB.Model(&User{}).Where("email = ?", email).Update("password", hashedPassword).Error
	return err
}

func IsAdmin(userId int) bool {
	if userId == 0 {
		return false
	}
	var user User
	err := DB.Where("id = ?", userId).Select("role").Find(&user).Error
	if err != nil {
		logger.SysError("no such user " + err.Error())
		return false
	}
	return user.Role >= RoleAdminUser
}

func IsUserEnabled(userId int) (bool, error) {
	if userId == 0 {
		return false, errors.New("user id is empty")
	}
	var user User
	err := DB.Where("id = ?", userId).Select("status").Find(&user).Error
	if err != nil {
		return false, err
	}
	return user.Status == UserStatusEnabled, nil
}

func GetUserBalance(id int) (money.Amount, error) {
	return readUserBalance(DB, id)
}

func GetUserSpentAmount(id int) (money.Amount, error) {
	var user User
	err := DB.Select("spent_amount").Take(&user, "id = ?", id).Error
	return user.SpentAmount, err
}

func readUserBalance(db *gorm.DB, id int) (money.Amount, error) {
	var user User
	err := db.Select("balance").Take(&user, "id = ?", id).Error
	return user.Balance, err
}

func GetUserGroup(id int) (group string, err error) {
	groupCol := "`group`"
	if common.UsingPostgreSQL {
		groupCol = `"group"`
	}

	err = DB.Model(&User{}).Where("id = ?", id).Select(groupCol).Find(&group).Error
	return group, err
}

// CreditUserWithLog records a credit with its committed balances.
func CreditUserWithLog(ctx context.Context, amount money.Amount, log *Log) error {
	if log == nil {
		return errors.New("缺少余额变动日志")
	}
	var change userBalanceChange
	if err := walletTransaction(DB.WithContext(ctx), func(tx *gorm.DB) error {
		var err error
		change, err = creditUserBalance(tx, log.UserId, amount)
		return err
	}); err != nil {
		return err
	}
	change.record(ctx, log)
	return nil
}

type userBalanceChange struct {
	before, after, delta money.Amount
}

func (change userBalanceChange) record(ctx context.Context, log *Log) {
	log.Amount = change.delta
	log.AmountBefore, log.AmountAfter = &change.before, &change.after
	RecordAmountLog(ctx, log)
}

func creditUserBalance(tx *gorm.DB, id int, amount money.Amount) (userBalanceChange, error) {
	if amount < 0 {
		return userBalanceChange{}, errNegativeAmount
	}
	before, err := readUserBalance(lockWalletRow(tx), id)
	if err != nil {
		return userBalanceChange{}, err
	}
	if amount == 0 {
		return userBalanceChange{before: before, after: before}, nil
	}
	updated, err := money.Add(before, amount)
	if err != nil {
		return userBalanceChange{}, err
	}
	if err := checkRelayRefundHeadroom(tx, id, 0, updated); err != nil {
		return userBalanceChange{}, err
	}
	if err := requireWalletWrite(tx.Model(&User{}).Where("id = ?", id).Update("balance", updated)); err != nil {
		return userBalanceChange{}, err
	}
	after, err := readUserBalance(tx, id)
	if err != nil {
		return userBalanceChange{}, err
	}
	delta, err := money.Sub(after, before)
	if err != nil {
		return userBalanceChange{}, err
	}
	if after != updated {
		if err := checkRelayRefundHeadroom(tx, id, 0, after); err != nil {
			return userBalanceChange{}, err
		}
	}
	return userBalanceChange{before: before, after: after, delta: delta}, nil
}

func GetRootUserEmail() (email string) {
	DB.Model(&User{}).Where("role = ?", RoleRootUser).Select("email").Find(&email)
	return email
}

func GetUsernameById(id int) (username string) {
	DB.Model(&User{}).Where("id = ?", id).Select("username").Find(&username)
	return username
}
