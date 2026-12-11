package model

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/common/money"
	billingratio "jiewai-api/relay/billing/ratio"
)

const groupRatioOption = "GroupRatio"

type Option struct {
	Key   string `json:"key" gorm:"primaryKey"`
	Value string `json:"value"`
}

func AllOption() ([]*Option, error) {
	var options []*Option
	var err error
	err = DB.Find(&options).Error
	return options, err
}

func InitOptionMap() {
	config.OptionMapRWMutex.Lock()
	groupRatioValue, ok := config.OptionMap[groupRatioOption]
	if !ok {
		groupRatioValue = billingratio.GroupRatio2JSONString()
	}
	config.OptionMap = make(map[string]string)
	config.OptionMap["PasswordLoginEnabled"] = strconv.FormatBool(config.PasswordLoginEnabled)
	config.OptionMap["PasswordRegisterEnabled"] = strconv.FormatBool(config.PasswordRegisterEnabled)
	config.OptionMap["EmailVerificationEnabled"] = strconv.FormatBool(config.EmailVerificationEnabled)
	config.OptionMap["GitHubOAuthEnabled"] = strconv.FormatBool(config.GitHubOAuthEnabled)
	config.OptionMap["OidcEnabled"] = strconv.FormatBool(config.OidcEnabled)
	config.OptionMap["WeChatAuthEnabled"] = strconv.FormatBool(config.WeChatAuthEnabled)
	config.OptionMap["TurnstileCheckEnabled"] = strconv.FormatBool(config.TurnstileCheckEnabled)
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
	config.OptionMap["SMTPFrom"] = ""
	config.OptionMap["SMTPPort"] = strconv.Itoa(config.SMTPPort)
	config.OptionMap["SMTPAccount"] = ""
	config.OptionMap["SMTPToken"] = ""
	config.OptionMap["Notice"] = ""
	config.OptionMap["About"] = ""
	config.OptionMap["HomePageContent"] = ""
	config.OptionMap["Footer"] = config.Footer
	config.OptionMap["SystemName"] = config.SystemName
	config.OptionMap["Logo"] = config.Logo
	config.OptionMap["ServerAddress"] = ""
	config.OptionMap["GitHubClientId"] = ""
	config.OptionMap["GitHubClientSecret"] = ""
	config.OptionMap["WeChatServerAddress"] = ""
	config.OptionMap["WeChatServerToken"] = ""
	config.OptionMap["WeChatAccountQRCodeImageURL"] = ""
	config.OptionMap["MessagePusherAddress"] = ""
	config.OptionMap["MessagePusherToken"] = ""
	config.OptionMap["TurnstileSiteKey"] = ""
	config.OptionMap["TurnstileSecretKey"] = ""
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
	loadOptionsFromDatabase()
}

func loadOptionsFromDatabase() {
	modelPriceWriteMu.Lock()
	defer modelPriceWriteMu.Unlock()

	options, err := AllOption()
	if err != nil {
		logger.SysError("failed to load options: " + err.Error())
		return
	}
	var encodedPrices, legacyPrices string
	for _, option := range options {
		switch option.Key {
		case modelPricesOption:
			encodedPrices = option.Value
			continue
		case modelTokenPricesOption:
			legacyPrices = option.Value
			continue
		case "Theme", "ModelRatio", "CompletionRatio":
			continue
		}
		err := updateOptionMap(option.Key, option.Value)
		if err != nil {
			logger.SysError("failed to update option map: " + err.Error())
		}
	}
	if encodedPrices == "" {
		encodedPrices = legacyPrices
	}
	prices, err := decodeModelPrices(encodedPrices)
	if err != nil {
		logger.SysError("failed to load model prices: " + err.Error())
		return
	}
	replaceModelPrices(prices)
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
	switch key {
	case "QuotaPerUnit", "DisplayInCurrencyEnabled", "QuotaForNewUser", "QuotaForInviter", "QuotaForInvitee", "QuotaRemindThreshold", "PreConsumedQuota":
		return errors.New("旧额度设置已停用。")
	case "ReservationTokenBuffer":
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
	if key == "Theme" {
		return errors.New("无效的主题")
	}
	switch key {
	case modelPricesOption, modelTokenPricesOption:
		return errors.New("请通过模型价格接口更新价格。")
	case "ModelRatio", "CompletionRatio":
		return errors.New("模型倍率已停用，请设置模型价格。")
	}
	if key == LogRetentionOption {
		return ValidateLogRetention(value)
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
		return updateGroupRatioOption(value, true)
	}
	if err := validateOption(key, value); err != nil {
		return err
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

// Both the update and the database reload call this with modelPriceWriteMu held.
func updateGroupRatioOption(value string, save bool) error {
	publish, err := billingratio.PrepareGroupRatioUpdate(value)
	if err != nil {
		return err
	}
	if save {
		if err := DB.Save(&Option{Key: groupRatioOption, Value: value}).Error; err != nil {
			return err
		}
	}
	config.OptionMapRWMutex.Lock()
	defer config.OptionMapRWMutex.Unlock()
	if config.OptionMap == nil {
		config.OptionMap = make(map[string]string)
	}
	publish()
	config.OptionMap[groupRatioOption] = value
	return nil
}

func updateOptionMap(key string, value string) error {
	if key == groupRatioOption {
		return updateGroupRatioOption(value, false)
	}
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
		case "EmailVerificationEnabled":
			config.EmailVerificationEnabled = boolValue
		case "GitHubOAuthEnabled":
			config.GitHubOAuthEnabled = boolValue
		case "OidcEnabled":
			config.OidcEnabled = boolValue
		case "WeChatAuthEnabled":
			config.WeChatAuthEnabled = boolValue
		case "TurnstileCheckEnabled":
			config.TurnstileCheckEnabled = boolValue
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
	case "SMTPFrom":
		config.SMTPFrom = value
	case "SMTPToken":
		config.SMTPToken = value
	case "ServerAddress":
		config.ServerAddress = value
	case "GitHubClientId":
		config.GitHubClientId = value
	case "GitHubClientSecret":
		config.GitHubClientSecret = value
	case "LarkClientId":
		config.LarkClientId = value
	case "LarkClientSecret":
		config.LarkClientSecret = value
	case "OidcClientId":
		config.OidcClientId = value
	case "OidcClientSecret":
		config.OidcClientSecret = value
	case "OidcWellKnown":
		config.OidcWellKnown = value
	case "OidcAuthorizationEndpoint":
		config.OidcAuthorizationEndpoint = value
	case "OidcTokenEndpoint":
		config.OidcTokenEndpoint = value
	case "OidcUserinfoEndpoint":
		config.OidcUserinfoEndpoint = value
	case "Footer":
		config.Footer = value
	case "SystemName":
		config.SystemName = value
	case "Logo":
		config.Logo = value
	case "WeChatServerAddress":
		config.WeChatServerAddress = value
	case "WeChatServerToken":
		config.WeChatServerToken = value
	case "WeChatAccountQRCodeImageURL":
		config.WeChatAccountQRCodeImageURL = value
	case "MessagePusherAddress":
		config.MessagePusherAddress = value
	case "MessagePusherToken":
		config.MessagePusherToken = value
	case "TurnstileSiteKey":
		config.TurnstileSiteKey = value
	case "TurnstileSecretKey":
		config.TurnstileSecretKey = value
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
