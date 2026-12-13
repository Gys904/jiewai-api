package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	billingratio "jiewai-api/relay/billing/ratio"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	groupRatioOption         = "GroupRatio"
	emailVerificationOption  = "EmailVerificationEnabled"
	smtpFromOption           = "SMTPFrom"
	turnstileCheckOption     = "TurnstileCheckEnabled"
	turnstileSiteKeyOption   = "TurnstileSiteKey"
	turnstileSecretKeyOption = "TurnstileSecretKey"
)

// Keep local publication of related options ordered with database reloads.
var (
	emailOptionWriteMu     sync.Mutex
	turnstileOptionWriteMu sync.Mutex
)

type Option struct {
	Key   string `json:"key" gorm:"primaryKey"`
	Value string `json:"value"`
}

func AllOption() ([]*Option, error) {
	return readOptions(context.Background())
}

func readOptions(ctx context.Context) ([]*Option, error) {
	var options []*Option
	err := credentialDB(DB).WithContext(ctx).Find(&options).Error
	return options, err
}

func InitOptionMap() {
	initOptionMapDefaults()
	loadOptionsFromDatabase()
}

// InitOptionMapForStartup checks a launcher-controlled boot's settings and prices
// before publishing anything. Missing optional rows still use the normal defaults.
func InitOptionMapForStartup(ctx context.Context) error {
	return loadOptions(ctx, true)
}

func initOptionMapDefaults() {
	config.OptionMapRWMutex.Lock()
	groupRatioValue, ok := config.OptionMap[groupRatioOption]
	if !ok {
		groupRatioValue = billingratio.GroupRatio2JSONString()
	}
	config.OptionMap = make(map[string]string)
	config.OptionMap["PasswordLoginEnabled"] = strconv.FormatBool(config.PasswordLoginEnabled)
	config.OptionMap["PasswordRegisterEnabled"] = strconv.FormatBool(config.PasswordRegisterEnabled)
	config.OptionMap[emailVerificationOption] = strconv.FormatBool(config.EmailVerificationEnabled)
	oauthOptionValues(nil).publishLocked()
	config.OptionMap[turnstileCheckOption] = strconv.FormatBool(config.TurnstileCheckEnabled)
	config.OptionMap["RegisterEnabled"] = strconv.FormatBool(config.RegisterEnabled)
	config.OptionMap["AutomaticDisableChannelEnabled"] = strconv.FormatBool(config.AutomaticDisableChannelEnabled)
	config.OptionMap["AutomaticEnableChannelEnabled"] = strconv.FormatBool(config.AutomaticEnableChannelEnabled)
	config.OptionMap["ApproximateTokenEnabled"] = strconv.FormatBool(config.ApproximateTokenEnabled)
	config.OptionMap["LogConsumeEnabled"] = strconv.FormatBool(config.LogConsumeEnabled)
	config.OptionMap[config.DisplayCurrencyOption] = config.DefaultDisplayCurrency
	config.OptionMap["DisplayTokenStatEnabled"] = strconv.FormatBool(config.DisplayTokenStatEnabled)
	config.OptionMap["ChannelDisableThreshold"] = strconv.FormatFloat(config.ChannelDisableThreshold, 'f', -1, 64)
	config.OptionMap["EmailDomainRestrictionEnabled"] = strconv.FormatBool(config.EmailDomainRestrictionEnabled)
	config.OptionMap["EmailDomainWhitelist"] = strings.Join(config.EmailDomainWhitelist, ",")
	config.OptionMap["SMTPServer"] = ""
	config.OptionMap[smtpFromOption] = config.SMTPFrom
	config.OptionMap["SMTPPort"] = strconv.Itoa(config.SMTPPort)
	config.OptionMap["SMTPAccount"] = ""
	config.OptionMap["SMTPToken"] = ""
	config.OptionMap["Notice"] = ""
	config.OptionMap["About"] = ""
	config.OptionMap["HomePageContent"] = ""
	config.OptionMap["Footer"] = config.Footer
	config.OptionMap["SystemName"] = config.SystemName
	config.OptionMap["Logo"] = config.Logo
	config.OptionMap["MessagePusherAddress"] = ""
	config.OptionMap["MessagePusherToken"] = ""
	config.OptionMap[turnstileSiteKeyOption] = config.TurnstileSiteKey
	config.OptionMap[turnstileSecretKeyOption] = config.TurnstileSecretKey
	config.OptionMap["SignupBonus"] = config.SignupBonus.String()
	config.OptionMap["InviterBonus"] = config.InviterBonus.String()
	config.OptionMap["InviteeBonus"] = config.InviteeBonus.String()
	config.OptionMap["LowBalanceThreshold"] = config.LowBalanceThreshold.String()
	config.OptionMap["ReservationTokenBuffer"] = strconv.FormatInt(config.ReservationTokenBuffer, 10)
	config.OptionMap[groupRatioOption] = groupRatioValue
	config.OptionMap["TopUpLink"] = config.TopUpLink
	config.OptionMap["ChatLink"] = config.ChatLink
	config.OptionMap["RetryTimes"] = strconv.Itoa(config.RetryTimes)
	config.OptionMapRWMutex.Unlock()
}

func loadOptionsFromDatabase() {
	if err := loadOptions(context.Background(), false); err != nil {
		logger.SysError(err.Error())
	}
}

func loadOptions(ctx context.Context, startup bool) error {
	modelPriceWriteMu.Lock()
	defer modelPriceWriteMu.Unlock()
	emailOptionWriteMu.Lock()
	defer emailOptionWriteMu.Unlock()
	turnstileOptionWriteMu.Lock()
	defer turnstileOptionWriteMu.Unlock()
	oauthOptionWriteMu.Lock()
	defer oauthOptionWriteMu.Unlock()

	options, err := readOptions(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("failed to load options: %w", ctx.Err())
		}
		// A database/scan error could contain stored credentials.
		return errors.New("failed to load options from database")
	}
	var encodedPrices string
	var groupRatio *Option
	var ordinary []*Option
	email := emailOptions{verification: "false"}
	turnstile := turnstileOptions{enabled: "false"}
	oauth := make(oauthOptionValues, len(oauthOptionKeys))
	for _, option := range options {
		if startup {
			if err := validateStartupOption(option.Key, option.Value); err != nil {
				return err
			}
		}
		if isOAuthOption(option.Key) {
			oauth[option.Key] = option.Value
			continue
		}
		switch option.Key {
		case modelPricesOption:
			encodedPrices = option.Value
		case groupRatioOption:
			groupRatio = option
		case emailVerificationOption:
			email.verification = option.Value
		case smtpFromOption:
			email.from = option.Value
		case turnstileCheckOption:
			turnstile.enabled = option.Value
		case turnstileSiteKeyOption:
			turnstile.siteKey = option.Value
		case turnstileSecretKeyOption:
			turnstile.secretKey = option.Value
		default:
			ordinary = append(ordinary, option)
		}
	}
	var publishRatios func()
	if groupRatio != nil {
		publishRatios, err = billingratio.PrepareGroupRatioUpdate(groupRatio.Value)
		if err != nil {
			err = fmt.Errorf("invalid %s option: %w", groupRatioOption, err)
			if startup {
				return err
			}
			logger.SysError(err.Error())
		}
	}
	prices, priceErr := decodeModelPrices(encodedPrices)
	if priceErr != nil {
		err := fmt.Errorf("failed to load model prices: %w", priceErr)
		if startup {
			return err
		}
		logger.SysError(err.Error())
	}
	if startup {
		if email.verification == "true" && strings.TrimSpace(email.from) == "" {
			return fmt.Errorf("invalid %s option: %w", emailVerificationOption, errEmailSenderRequired)
		}
		if turnstile.enabled == "true" && !turnstile.hasKeys() {
			return fmt.Errorf("invalid %s option: %w", turnstileCheckOption, errTurnstileKeysRequired)
		}
		for _, key := range []string{githubOAuthEnabledOption, googleOAuthEnabledOption} {
			if err := oauth.validateWrite(key); err != nil {
				return fmt.Errorf("invalid %s option: %w", key, err)
			}
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("failed to load options: %w", err)
		}
		initOptionMapDefaults()
	}
	for _, option := range ordinary {
		if err := updateOptionMap(option.Key, option.Value); err != nil {
			logger.SysError("failed to update option map: " + err.Error())
		}
	}
	if publishRatios != nil {
		publishGroupRatioOption(groupRatio.Value, publishRatios)
	}
	// Publish each group from the same database snapshot.
	email.publish()
	turnstile.publish()
	oauth.publish()
	if priceErr == nil {
		replaceModelPrices(prices)
	}
	return nil
}

// Check only known auth switches and settings that affect prices or balances.
// Optional, obsolete and presentation options still use normal refresh behavior.
func validateStartupOption(key, value string) error {
	switch key {
	case "PasswordLoginEnabled", "PasswordRegisterEnabled", "RegisterEnabled", "EmailDomainRestrictionEnabled",
		emailVerificationOption, turnstileCheckOption, githubOAuthEnabledOption, googleOAuthEnabledOption, "ApproximateTokenEnabled":
		if value != "true" && value != "false" {
			return fmt.Errorf("%s must be true or false", key)
		}
	case "SignupBonus", "InviterBonus", "InviteeBonus", "ReservationTokenBuffer":
		if err := ValidateLedgerOption(key, value); err != nil {
			return fmt.Errorf("invalid %s option: %w", key, err)
		}
	}
	return nil
}

func SyncOptions(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		logger.SysLog("syncing options from database")
		loadOptionsFromDatabase()
	}
}

func ledgerAmountOption(key string) *money.Amount {
	switch key {
	case "SignupBonus":
		return &config.SignupBonus
	case "InviterBonus":
		return &config.InviterBonus
	case "InviteeBonus":
		return &config.InviteeBonus
	case "LowBalanceThreshold":
		return &config.LowBalanceThreshold
	}
	return nil
}

func ValidateLedgerOption(key, value string) error {
	if key == "ReservationTokenBuffer" {
		if count, err := strconv.ParseInt(value, 10, 64); err != nil || count < 0 {
			return errors.New("预扣 Token 缓冲量须为非负整数。")
		}
	}
	if ledgerAmountOption(key) != nil {
		if amount, err := money.Parse(value); err != nil || amount < 0 {
			return errors.New("请输入大于或等于 0 的金额（最多 8 位小数）。")
		}
	}
	return nil
}

func validateOption(key string, value string) error {
	if err := ValidateLedgerOption(key, value); err != nil {
		return err
	}
	if key == modelPricesOption {
		return errors.New("请通过模型价格接口更新价格。")
	}
	if key == LogRetentionOption {
		return ValidateLogRetention(value)
	}
	config.OptionMapRWMutex.RLock()
	_, known := config.OptionMap[key]
	config.OptionMapRWMutex.RUnlock()
	if !known {
		return errors.New("未知设置项。")
	}
	if key != config.DisplayCurrencyOption || value == "CNY" || value == "USD" {
		return nil
	}
	if !strings.HasPrefix(value, config.CustomDisplayCurrencyPrefix) {
		return errors.New("请选择人民币、美元或自定义单位。")
	}
	name := strings.TrimSpace(strings.TrimPrefix(value, config.CustomDisplayCurrencyPrefix))
	if name == "" || strings.ContainsAny(name, "\r\n") {
		return errors.New("请输入单行的自定义单位名称。")
	}
	return nil
}

func UpdateOption(key string, value string) error {
	if key == groupRatioOption {
		// A reload must not publish an older database snapshot after this write.
		modelPriceWriteMu.Lock()
		defer modelPriceWriteMu.Unlock()
		return updateGroupRatioOption(value)
	}
	if err := validateOption(key, value); err != nil {
		return err
	}
	if isOAuthOption(key) {
		return updateOAuthOption(key, value)
	}
	switch key {
	case emailVerificationOption, smtpFromOption:
		emailOptionWriteMu.Lock()
		defer emailOptionWriteMu.Unlock()
		email, err := writeEmailOption(DB, key, value)
		if err != nil {
			return err
		}
		email.publish()
		return nil
	case turnstileCheckOption, turnstileSiteKeyOption, turnstileSecretKeyOption:
		turnstileOptionWriteMu.Lock()
		defer turnstileOptionWriteMu.Unlock()
		turnstile, err := writeTurnstileOption(DB, key, value)
		if err != nil {
			return err
		}
		turnstile.publish()
		return nil
	}
	// Save to database first
	option := Option{
		Key: key,
	}
	// https://gorm.io/docs/update.html#Save-All-Fields
	if err := DB.FirstOrCreate(&option, Option{Key: key}).Error; err != nil {
		return err
	}
	option.Value = value
	// Save is a combination function.
	// If save value does not contain primary key, it will execute Create,
	// otherwise it will execute Update (with all fields).
	if err := DB.Save(&option).Error; err != nil {
		return err
	}
	// Update OptionMap
	return updateOptionMap(key, value)
}

// Use the enable row as the shared lock for all writers in an option group.
// Upserting first handles an absent row and takes SQLite's write lock before reads.
func lockOptionSwitch(tx *gorm.DB, key string) (string, error) {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: key, Value: "false"}).Error; err != nil {
		return "", err
	}
	var option Option
	err := optionForUpdate(tx, key).Take(&option).Error
	return option.Value, err
}

func optionForUpdate(tx *gorm.DB, key string) *gorm.DB {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(clause.Eq{Column: "key", Value: key})
}

type emailOptions struct {
	verification string
	from         string
}

var errEmailSenderRequired = errors.New("启用邮箱验证前，请填写 SMTP 发送者邮箱。")

func writeEmailOption(db *gorm.DB, key, value string) (emailOptions, error) {
	var email emailOptions
	err := db.Transaction(func(tx *gorm.DB) error {
		verification, err := lockOptionSwitch(tx, emailVerificationOption)
		if err != nil {
			return err
		}
		// Read the companion after taking the shared lock so rows inserted by
		// the previous writer are visible.
		var sender Option
		if err := optionForUpdate(tx, smtpFromOption).Find(&sender).Error; err != nil {
			return err
		}
		email = emailOptions{verification: verification, from: sender.Value}
		switch key {
		case emailVerificationOption:
			if value == "true" && strings.TrimSpace(email.from) == "" {
				return errEmailSenderRequired
			}
			email.verification = value
		case smtpFromOption:
			value = strings.TrimSpace(value)
			if value == "" && email.verification == "true" {
				return errors.New("请先关闭邮箱验证，再清空 SMTP 发送者邮箱。")
			}
			email.from = value
		}
		return tx.Save(&Option{Key: key, Value: value}).Error
	})
	return email, err
}

// Both the update and the database reload call this with emailOptionWriteMu held.
func (email emailOptions) publish() {
	config.OptionMapRWMutex.Lock()
	defer config.OptionMapRWMutex.Unlock()
	config.OptionMap[emailVerificationOption] = email.verification
	config.OptionMap[smtpFromOption] = email.from
	config.EmailVerificationEnabled = email.verification == "true"
	config.SMTPFrom = email.from
}

type turnstileOptions struct {
	enabled   string
	siteKey   string
	secretKey string
}

func (turnstile turnstileOptions) hasKeys() bool {
	return strings.TrimSpace(turnstile.siteKey) != "" && strings.TrimSpace(turnstile.secretKey) != ""
}

var (
	errTurnstileKeysRequired = errors.New("启用 Turnstile 校验前，请填写 Site Key 和 Secret Key。")
	errTurnstileDisableFirst = errors.New("请先关闭 Turnstile 校验，再清空 Site Key 或 Secret Key。")
)

func writeTurnstileOption(db *gorm.DB, key, value string) (turnstileOptions, error) {
	if key == turnstileCheckOption && value != "true" && value != "false" {
		return turnstileOptions{}, errors.New("Turnstile 校验开关必须为 true 或 false。")
	}
	var turnstile turnstileOptions
	err := credentialDB(db).Transaction(func(tx *gorm.DB) error {
		enabled, err := lockOptionSwitch(tx, turnstileCheckOption)
		if err != nil {
			return err
		}
		var site, secret Option
		if err := optionForUpdate(tx, turnstileSiteKeyOption).Find(&site).Error; err != nil {
			return err
		}
		if err := optionForUpdate(tx, turnstileSecretKeyOption).Find(&secret).Error; err != nil {
			return err
		}
		turnstile = turnstileOptions{enabled: enabled, siteKey: site.Value, secretKey: secret.Value}
		switch key {
		case turnstileCheckOption:
			if value == "true" && !turnstile.hasKeys() {
				return errTurnstileKeysRequired
			}
			turnstile.enabled = value
		case turnstileSiteKeyOption, turnstileSecretKeyOption:
			value = strings.TrimSpace(value)
			if value == "" && turnstile.enabled == "true" {
				return errTurnstileDisableFirst
			}
			if key == turnstileSiteKeyOption {
				turnstile.siteKey = value
			} else {
				turnstile.secretKey = value
			}
		}
		return tx.Save(&Option{Key: key, Value: value}).Error
	})
	switch err {
	case nil:
		return turnstile, nil
	case errTurnstileKeysRequired, errTurnstileDisableFirst:
		return turnstileOptions{}, err
	default:
		// Database errors can include the credential value.
		return turnstileOptions{}, errors.New("无法保存 Turnstile 设置，请重试。")
	}
}

// Both the update and the database reload call this with turnstileOptionWriteMu held.
func (turnstile turnstileOptions) publish() {
	turnstile.siteKey = strings.TrimSpace(turnstile.siteKey)
	turnstile.secretKey = strings.TrimSpace(turnstile.secretKey)
	config.OptionMapRWMutex.Lock()
	defer config.OptionMapRWMutex.Unlock()
	config.OptionMap[turnstileCheckOption] = turnstile.enabled
	config.OptionMap[turnstileSiteKeyOption] = turnstile.siteKey
	config.OptionMap[turnstileSecretKeyOption] = turnstile.secretKey
	// Keep the stored enable flag even if old data is missing a key. Verification
	// must fail closed until the configuration is repaired or explicitly disabled.
	config.TurnstileCheckEnabled = turnstile.enabled == "true"
	config.TurnstileSiteKey = turnstile.siteKey
	config.TurnstileSecretKey = turnstile.secretKey
}

func updateGroupRatioOption(value string) error {
	publish, err := billingratio.PrepareGroupRatioUpdate(value)
	if err != nil {
		return err
	}
	if err := DB.Save(&Option{Key: groupRatioOption, Value: value}).Error; err != nil {
		return err
	}
	publishGroupRatioOption(value, publish)
	return nil
}

// Both the update and the database reload call this with modelPriceWriteMu held.
func publishGroupRatioOption(value string, publish func()) {
	config.OptionMapRWMutex.Lock()
	defer config.OptionMapRWMutex.Unlock()
	if config.OptionMap == nil {
		config.OptionMap = make(map[string]string)
	}
	publish()
	config.OptionMap[groupRatioOption] = value
}

func updateOptionMap(key string, value string) error {
	if err := validateOption(key, value); err != nil {
		return err
	}
	config.OptionMapRWMutex.Lock()
	defer config.OptionMapRWMutex.Unlock()
	config.OptionMap[key] = value
	if amount := ledgerAmountOption(key); amount != nil {
		*amount, _ = money.Parse(value) // Already validated above.
		return nil
	}
	if strings.HasSuffix(key, "Enabled") {
		boolValue := value == "true"
		switch key {
		case "PasswordRegisterEnabled":
			config.PasswordRegisterEnabled = boolValue
		case "PasswordLoginEnabled":
			config.PasswordLoginEnabled = boolValue
		case "RegisterEnabled":
			config.RegisterEnabled = boolValue
		case "EmailDomainRestrictionEnabled":
			config.EmailDomainRestrictionEnabled = boolValue
		case "AutomaticDisableChannelEnabled":
			config.AutomaticDisableChannelEnabled = boolValue
		case "AutomaticEnableChannelEnabled":
			config.AutomaticEnableChannelEnabled = boolValue
		case "ApproximateTokenEnabled":
			config.ApproximateTokenEnabled = boolValue
		case "LogConsumeEnabled":
			config.LogConsumeEnabled = boolValue
		case "DisplayTokenStatEnabled":
			config.DisplayTokenStatEnabled = boolValue
		}
	}
	switch key {
	case "EmailDomainWhitelist":
		config.EmailDomainWhitelist = strings.Split(value, ",")
	case "SMTPServer":
		config.SMTPServer = value
	case "SMTPPort":
		intValue, _ := strconv.Atoi(value)
		config.SMTPPort = intValue
	case "SMTPAccount":
		config.SMTPAccount = value
	case "SMTPToken":
		config.SMTPToken = value
	case "Footer":
		config.Footer = value
	case "SystemName":
		config.SystemName = value
	case "Logo":
		config.Logo = value
	case "MessagePusherAddress":
		config.MessagePusherAddress = value
	case "MessagePusherToken":
		config.MessagePusherToken = value
	case "ReservationTokenBuffer":
		config.ReservationTokenBuffer, _ = strconv.ParseInt(value, 10, 64)
	case "RetryTimes":
		config.RetryTimes, _ = strconv.Atoi(value)
	case "TopUpLink":
		config.TopUpLink = value
	case "ChatLink":
		config.ChatLink = value
	case "ChannelDisableThreshold":
		config.ChannelDisableThreshold, _ = strconv.ParseFloat(value, 64)
	}
	return nil
}
