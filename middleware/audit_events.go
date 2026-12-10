package middleware

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/money"
	"jiewai-api/model"
)

type auditRouteKey struct{ method, route string }
type auditPrepare func(*gin.Context, *auditObservation)

type auditRoute struct {
	category string
	action   string
	target   string
	rootOnly bool
	prepare  auditPrepare
}

func auditOperation(action, target string, prepare auditPrepare) auditRoute {
	return auditRoute{category: model.AuditCategoryOperation, action: action, target: target, prepare: prepare}
}

func auditRootOperation(action, target string, prepare auditPrepare) auditRoute {
	route := auditOperation(action, target, prepare)
	route.rootOnly = true
	return route
}

func auditSecurity(action, target string, prepare auditPrepare) auditRoute {
	return auditRoute{category: model.AuditCategorySecurity, action: action, target: target, prepare: prepare}
}

var auditRoutes = map[auditRouteKey]auditRoute{
	{http.MethodPost, "/api/user/login"}:                  auditSecurity("password_login", "user", auditPasswordLogin),
	{http.MethodGet, "/api/oauth/github"}:                 auditSecurity("github_login", "user", auditOAuth),
	{http.MethodGet, "/api/oauth/oidc"}:                   auditSecurity("oidc_login", "user", auditOAuth),
	{http.MethodGet, "/api/oauth/lark"}:                   auditSecurity("lark_login", "user", auditOAuth),
	{http.MethodGet, "/api/oauth/wechat"}:                 auditSecurity("wechat_login", "user", auditWeChatLogin),
	{http.MethodGet, "/api/user/logout"}:                  auditSecurity("logout", "user", nil),
	{http.MethodPut, "/api/user/self"}:                    auditSecurity("account_update", "user", auditSelfUpdate),
	{http.MethodDelete, "/api/user/self"}:                 auditSecurity("account_delete", "user", nil),
	{http.MethodPost, "/api/user/reset"}:                  auditSecurity("password_reset", "user", auditResetPassword),
	{http.MethodGet, "/api/oauth/email/bind"}:             auditSecurity("email_bind", "user", nil),
	{http.MethodGet, "/api/oauth/wechat/bind"}:            auditSecurity("wechat_bind", "user", nil),
	{http.MethodPost, "/api/token/"}:                      auditSecurity("api_key_create", "api_key", auditAPIKeyCreate),
	{http.MethodPut, "/api/token/"}:                       auditSecurity("api_key_update", "api_key", auditAPIKeyUpdate),
	{http.MethodDelete, "/api/token/:id"}:                 auditSecurity("api_key_revoke", "api_key", auditPathID),
	{http.MethodPost, "/api/user/system_tokens"}:          auditSecurity("system_token_create", "system_token", auditSystemTokenCreate),
	{http.MethodDelete, "/api/user/system_tokens/:id"}:    auditSecurity("system_token_revoke", "system_token", nil),
	{http.MethodGet, "/api/user/token"}:                   auditSecurity("system_token_rotate", "system_token", nil),
	{http.MethodPost, "/api/user/"}:                       auditOperation("user_create", "user", auditUserCreate),
	{http.MethodPut, "/api/user/"}:                        auditOperation("user_update", "user", auditUserUpdate),
	{http.MethodDelete, "/api/user/:id"}:                  auditOperation("user_delete", "user", auditUserDelete),
	{http.MethodPost, "/api/user/manage"}:                 auditOperation("user_manage", "user", auditUserManage),
	{http.MethodPost, "/api/topup"}:                       auditOperation("user_quota_topup", "user", auditAdminTopUp),
	{http.MethodPost, "/api/channel/"}:                    auditOperation("channel_create", "channel", auditChannelCreate),
	{http.MethodPut, "/api/channel/"}:                     auditOperation("channel_update", "channel", auditChannelUpdate),
	{http.MethodDelete, "/api/channel/:id"}:               auditOperation("channel_delete", "channel", auditPathID),
	{http.MethodDelete, "/api/channel/disabled"}:          auditOperation("channel_delete_disabled", "channel", auditAffectedCount),
	{http.MethodGet, "/api/channel/test"}:                 auditOperation("channel_test", "channel", nil),
	{http.MethodGet, "/api/channel/test/:id"}:             auditOperation("channel_test", "channel", auditPathID),
	{http.MethodGet, "/api/channel/update_balance/:id"}:   auditOperation("channel_balance_refresh", "channel", auditPathID),
	{http.MethodPost, "/api/model/channels/:id/test"}:     auditOperation("model_test", "channel", auditPathID),
	{http.MethodPost, "/api/model/channels/:id/models"}:   auditOperation("model_import", "channel", auditPathID),
	{http.MethodPut, "/api/model/channels/:id/models"}:    auditOperation("model_update", "channel", auditPathID),
	{http.MethodDelete, "/api/model/channels/:id/models"}: auditOperation("model_delete", "channel", auditPathID),
	{http.MethodPost, "/api/model/groups"}:                auditOperation("model_group_create", "model_group", auditModelGroupCreate),
	{http.MethodPut, "/api/model/groups/:id"}:             auditOperation("model_group_update", "model_group", auditPathID),
	{http.MethodDelete, "/api/model/groups/:id"}:          auditOperation("model_group_delete", "model_group", auditPathID),
	{http.MethodPut, "/api/option/model_prices"}:          auditRootOperation("model_price_update", "model_price", auditModelPrice),
	{http.MethodPut, "/api/option/"}:                      auditRootOperation("system_setting_update", "system_setting", auditSystemOption),
	{http.MethodPost, "/api/redemption/"}:                 auditOperation("redemption_create", "redemption", auditRedemptionCreate),
	{http.MethodPut, "/api/redemption/"}:                  auditOperation("redemption_update", "redemption", auditRedemptionUpdate),
	{http.MethodDelete, "/api/redemption/:id"}:            auditOperation("redemption_delete", "redemption", auditPathID),
	{http.MethodPost, "/api/user/topup"}:                  auditOperation("redemption_redeem", "redemption", auditRedemptionUse),
	{http.MethodDelete, "/api/log/"}:                      auditRootOperation("usage_logs_delete", "usage_log", auditUsageCleanup),
	{http.MethodPut, "/api/log/retention"}:                auditRootOperation("log_retention_update", "log_retention", auditRetentionUpdate),
}

func auditPasswordLogin(c *gin.Context, event *auditObservation) {
	event.actorSource = auditLogin
	probeAuditBody(c, func(input struct {
		Username string `json:"username"`
	}) {
		event.onFinish = func(success bool) {
			if !success {
				user := auditUserByName(c, input.Username)
				if user == nil {
					user = auditUserByEmail(c, input.Username)
				}
				event.setUserTarget(user)
			}
		}
	})
}

func auditOAuth(_ *gin.Context, event *auditObservation) {
	if event.session.id > 0 {
		event.log.Action = strings.TrimSuffix(event.log.Action, "_login") + "_bind"
		return
	}
	event.actorSource = auditLogin
}

func auditWeChatLogin(_ *gin.Context, event *auditObservation) {
	event.actorSource = auditLogin
}

func auditResetPassword(c *gin.Context, event *auditObservation) {
	event.actorSource = auditPasswordReset
	probeAuditBody(c, func(input struct {
		Email string `json:"email"`
	}) {
		event.onFinish = func(_ bool) {
			if input.Email == "" || model.DB == nil {
				return
			}
			// Password reset can affect duplicate legacy email addresses. Only
			// attribute it to an account if the email identifies a single user.
			var users []model.User
			if err := auditReadDB(c).Select("id", "username", "role").Where("email = ?", input.Email).Limit(2).Find(&users).Error; err != nil || len(users) > 1 {
				event.log.RootOnly = true
			} else if len(users) == 1 {
				event.setUserTarget(&users[0])
			}
		}
	})
}

// auditPasswordChange retains only whether a password change was requested.
type auditPasswordChange bool

func (changed *auditPasswordChange) UnmarshalJSON(data []byte) error {
	var value *string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value != nil {
		*changed = *value != "" && *value != "$I_LOVE_U" // UpdateSelf/UpdateUser sentinel
	}
	return nil
}

func auditSelfUpdate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		Password auditPasswordChange `json:"password"`
	}) {
		if input.Password {
			event.log.Action = "password_change"
		}
	})
}

func auditAPIKeyCreate(c *gin.Context, event *auditObservation) {
	var tokenID int
	event.onResponse = func(data []byte) {
		token, ok := auditResponseData[auditResourceID](data)
		if ok {
			tokenID = token.ID
		}
	}
	event.onFinish = func(success bool) {
		if success && tokenID > 0 {
			event.log.TargetID = strconv.Itoa(tokenID)
			event.log.After = auditTokenSnapshot(c, tokenID)
		}
	}
}

func auditSystemTokenCreate(_ *gin.Context, event *auditObservation) {
	type createdToken struct {
		ID string `json:"id"`
	}
	event.onResponse = func(data []byte) {
		if token, ok := auditResponseData[createdToken](data); ok && model.IsSystemTokenID(token.ID) {
			event.log.TargetID = token.ID
		}
	}
}

func noteAuditSystemTokenRevoke(c *gin.Context) {
	event := getAuditObservation(c)
	if event == nil || event.log.Action != "system_token_revoke" {
		return
	}
	// Resolve the ID after session checks and before the handler deletes it.
	id := model.FindSystemTokenID(c.Request.Context(), c.GetInt(ctxkey.Id), c.Param("id"))
	event.onFinish = func(success bool) {
		if success {
			event.log.TargetID = id
		}
	}
}

func auditAPIKeyUpdate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		ID     int `json:"id"`
		Status int `json:"status"`
	}) {
		if c.Query("status_only") != "" {
			switch input.Status {
			case model.TokenStatusDisabled:
				event.log.Action = "api_key_disable"
			case model.TokenStatusEnabled:
				event.log.Action = "api_key_enable"
			}
		}
		auditResource(c, event, input.ID, auditTokenSnapshot)
	})
}

func auditUserCreate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		Username string `json:"username"`
	}) {
		event.onFinish = func(success bool) {
			if success {
				user := auditUserByName(c, input.Username)
				event.setUserTarget(user)
				event.log.After = auditUserSnapshot(user)
			}
		}
	})
}

func auditUserUpdate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		ID       int                 `json:"id"`
		Password auditPasswordChange `json:"password"`
	}) {
		if input.ID <= 0 {
			return
		}
		event.log.TargetID = strconv.Itoa(input.ID)
		observeAdminUserChange(c, event, auditUserByID(c, input.ID), bool(input.Password))
	})
}

func auditUserManage(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		Username string `json:"username"`
		Action   string `json:"action"`
	}) {
		switch input.Action {
		case "enable", "disable", "promote", "demote", "delete":
			event.log.Action = "user_" + input.Action
		}
		observeAdminUserChange(c, event, auditUserByName(c, input.Username), false)
	})
}

func observeAdminUserChange(c *gin.Context, event *auditObservation, before *model.User, passwordChanged bool) {
	if before == nil {
		// Keep attempted changes to an unresolved account out of admin lists.
		event.log.RootOnly = true
		return
	}
	event.setUserTarget(before)
	event.log.Before = auditUserSnapshot(before)
	event.onFinish = func(success bool) {
		if !success {
			return
		}
		if passwordChanged {
			event.accountChanges = append(event.accountChanges, "password_change")
		}
		after := auditUserByID(c, before.Id)
		event.setUserTarget(after)
		event.log.After = auditUserSnapshot(after)
		if after != nil && before.Status != after.Status {
			event.accountChanges = append(event.accountChanges, "account_status_change")
		}
		if after != nil && before.Role != after.Role {
			event.accountChanges = append(event.accountChanges, "account_role_change")
		}
	}
}

func auditUserDelete(c *gin.Context, event *auditObservation) {
	auditPathID(c, event)
	id, _ := strconv.Atoi(event.log.TargetID)
	event.onFinish = func(success bool) {
		// User deletion is soft; the role is still available for access control.
		user := auditUserByID(c, id)
		if id > 0 && user == nil {
			event.log.RootOnly = true
		}
		event.setUserTarget(user)
		if success {
			event.log.After = auditUserSnapshot(user)
			if user != nil && user.Status == model.UserStatusDeleted {
				event.accountChanges = append(event.accountChanges, "account_status_change")
			}
		}
	}
}

func auditAdminTopUp(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		UserID int          `json:"user_id"`
		Amount money.Amount `json:"amount"`
	}) {
		if input.UserID <= 0 {
			return
		}
		event.log.TargetID = strconv.Itoa(input.UserID)
		user := auditUserByID(c, input.UserID)
		if user == nil {
			event.log.RootOnly = true
		}
		event.setUserTarget(user)
		// Record only the committed delta, never the caller's free-form remark.
		if input.Amount > 0 {
			event.log.After = &model.AuditSnapshot{AmountDelta: &input.Amount}
		}
	})
}

func auditChannelCreate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		Type     *int   `json:"type"`
		Config   string `json:"config"`
		Group    string `json:"group"`
		Priority *int64 `json:"priority"`
		Weight   *uint  `json:"weight"`
	}) {
		event.log.After = &model.AuditSnapshot{
			ChannelType: input.Type, AllowFast: auditFastFlag(input.Config),
			Group: auditLabel(input.Group), Priority: input.Priority, Weight: input.Weight,
		}
	})
}

func auditChannelUpdate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input auditResourceID) {
		auditResource(c, event, input.ID, auditChannelSnapshot)
	})
}

func auditModelGroupCreate(_ *gin.Context, event *auditObservation) {
	event.onResponse = func(data []byte) {
		if group, ok := auditResponseData[auditResourceID](data); ok && group.ID > 0 {
			event.log.TargetID = strconv.Itoa(group.ID)
		}
	}
}

func auditModelPrice(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		ModelName   string `json:"model_name"`
		ChannelType *int   `json:"channel_type"`
	}) {
		name := auditLabel(input.ModelName)
		if name == "" || input.ChannelType == nil {
			return
		}
		channelType := *input.ChannelType
		if prices, ok := model.GetModelPriceRates(name, channelType); ok {
			event.log.TargetID = strconv.Itoa(channelType) + ":" + name
			event.log.Before = &model.AuditSnapshot{Prices: &prices, ChannelType: &channelType}
		}
		event.onResponse = func(data []byte) {
			if prices, ok := auditResponseData[model.ModelPriceRates](data); ok {
				event.log.TargetID = strconv.Itoa(channelType) + ":" + name
				event.log.After = &model.AuditSnapshot{Prices: &prices, ChannelType: &channelType}
			}
		}
	})
}

func auditSystemOption(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		Key string `json:"key"`
	}) {
		kind := auditOptionType(input.Key)
		if kind == auditUnknownOption {
			return
		}
		event.log.TargetID = input.Key
		if input.Key == "GroupRatio" {
			event.log.Action, event.log.TargetType = "group_ratio_update", "group"
		}
		event.log.Before = auditOptionSnapshot(input.Key, kind)
		event.onFinish = func(success bool) {
			if success {
				event.log.After = auditOptionSnapshot(input.Key, kind)
			}
		}
	})
}

func auditRedemptionCreate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input struct {
		Count  int64        `json:"count"`
		Amount money.Amount `json:"amount"`
	}) {
		if input.Amount > 0 {
			event.log.After = &model.AuditSnapshot{Count: &input.Count, Amount: &input.Amount}
		}
	})
}

func auditRedemptionUpdate(c *gin.Context, event *auditObservation) {
	probeAuditBody(c, func(input auditResourceID) {
		auditResource(c, event, input.ID, auditRedemptionSnapshot)
	})
}

func auditRedemptionUse(_ *gin.Context, event *auditObservation) {
	event.onResponse = func(data []byte) {
		if amount, ok := auditResponseData[money.Amount](data); ok {
			event.log.After = &model.AuditSnapshot{AmountDelta: &amount}
		}
	}
}

func auditPathID(c *gin.Context, event *auditObservation) {
	if id, err := strconv.Atoi(c.Param("id")); err == nil && id > 0 {
		event.log.TargetID = strconv.Itoa(id)
	}
}

func auditAffectedCount(_ *gin.Context, event *auditObservation) {
	event.onResponse = func(data []byte) {
		if count, ok := auditResponseData[int64](data); ok {
			if event.log.After == nil {
				event.log.After = &model.AuditSnapshot{}
			}
			event.log.After.Count = &count
		}
	}
}

func auditUsageCleanup(c *gin.Context, event *auditObservation) {
	switch category := c.Query("category"); category {
	case model.AuditCategorySecurity, model.AuditCategoryOperation, "call", "quota", "channel":
		event.log.TargetID = category
	}
	if cutoff, err := strconv.ParseInt(c.Query("target_timestamp"), 10, 64); err == nil && cutoff > 0 {
		event.log.After = &model.AuditSnapshot{Cutoff: &cutoff}
	}
	auditAffectedCount(c, event)
}

func auditRetentionUpdate(_ *gin.Context, event *auditObservation) {
	event.onResponse = func(data []byte) {
		if days, ok := auditResponseData[model.AuditRetentionDays](data); ok {
			event.log.After = &model.AuditSnapshot{RetentionDays: &days}
		}
	}
}

type auditResourceID struct {
	ID int `json:"id"`
}

func auditResource(c *gin.Context, event *auditObservation, id int, snapshot func(*gin.Context, int) *model.AuditSnapshot) {
	if id <= 0 {
		return
	}
	event.log.TargetID = strconv.Itoa(id)
	event.log.Before = snapshot(c, id)
	event.onFinish = func(success bool) {
		if success {
			event.log.After = snapshot(c, id)
		}
	}
}

func auditReadDB(c *gin.Context) *gorm.DB {
	// Username/email probes can contain user input. Keep it out of SQL logs.
	return model.DB.WithContext(c.Request.Context()).Session(&gorm.Session{Logger: gormlogger.Discard})
}

func auditUserByID(c *gin.Context, id int) *model.User {
	if id <= 0 {
		return nil
	}
	return auditFindUser(c, "id = ?", id)
}

func auditUserByName(c *gin.Context, name string) *model.User {
	if name == "" {
		return nil
	}
	return auditFindUser(c, "username = ?", name)
}

func auditUserByEmail(c *gin.Context, email string) *model.User {
	if email == "" {
		return nil
	}
	return auditFindUser(c, "email = ?", email)
}

func auditFindUser(c *gin.Context, where string, arg any) *model.User {
	if model.DB == nil {
		return nil
	}
	var user model.User
	if auditReadDB(c).Select("id", "username", "role", "status", "group", "balance").Where(where, arg).First(&user).Error != nil {
		return nil
	}
	return &user
}

func auditUserSnapshot(user *model.User) *model.AuditSnapshot {
	if user == nil {
		return nil
	}
	return &model.AuditSnapshot{
		Group: auditLabel(user.Group), Role: &user.Role, Status: &user.Status, Amount: &user.Balance,
	}
}

func auditTokenSnapshot(c *gin.Context, id int) *model.AuditSnapshot {
	var token model.Token
	if model.DB == nil || auditReadDB(c).Select("status", "expired_time", "unlimited_quota", "remaining_amount").Where("user_id = ?", c.GetInt(ctxkey.Id)).Take(&token, id).Error != nil {
		return nil
	}
	return &model.AuditSnapshot{
		Status: &token.Status, ExpiredTime: &token.ExpiredTime, UnlimitedQuota: &token.UnlimitedQuota, Amount: &token.RemainingAmount,
	}
}

func auditChannelSnapshot(c *gin.Context, id int) *model.AuditSnapshot {
	var channel model.Channel
	if model.DB == nil || auditReadDB(c).Select("type", "status", "group", "weight", "priority", "config").Take(&channel, id).Error != nil {
		return nil
	}
	return &model.AuditSnapshot{
		ChannelType: &channel.Type, Status: &channel.Status, Group: auditLabel(channel.Group),
		Weight: channel.Weight, Priority: channel.Priority, AllowFast: auditFastFlag(channel.Config),
	}
}

func auditFastFlag(config string) *bool {
	var snapshot struct {
		AllowFast bool `json:"allow_fast"`
	}
	if config != "" && json.Unmarshal([]byte(config), &snapshot) != nil {
		return nil
	}
	return &snapshot.AllowFast
}

func auditRedemptionSnapshot(c *gin.Context, id int) *model.AuditSnapshot {
	var redemption model.Redemption
	if model.DB == nil || auditReadDB(c).Select("status", "amount").Take(&redemption, id).Error != nil {
		return nil
	}
	return &model.AuditSnapshot{Status: &redemption.Status, Amount: &redemption.Amount}
}

func auditLabel(value string) string {
	if len(value) > 160 {
		return ""
	}
	for _, r := range value {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_.:/@", r) {
			return ""
		}
	}
	return value
}

type auditOptionKind int

const (
	auditUnknownOption auditOptionKind = iota
	auditOptionNameOnly
	auditBooleanOption
	auditIntegerOption
	auditAmountOption
	auditNumberOption
)

func auditOptionType(key string) auditOptionKind {
	switch key {
	case "PasswordLoginEnabled", "PasswordRegisterEnabled", "EmailVerificationEnabled", "GitHubOAuthEnabled",
		"OidcEnabled", "WeChatAuthEnabled", "TurnstileCheckEnabled", "RegisterEnabled", "AutomaticDisableChannelEnabled",
		"AutomaticEnableChannelEnabled", "ApproximateTokenEnabled", "LogConsumeEnabled", "DisplayTokenStatEnabled",
		"EmailDomainRestrictionEnabled":
		return auditBooleanOption
	case "SMTPPort", "ReservationTokenBuffer", "RetryTimes":
		return auditIntegerOption
	case "SignupBonus", "InviterBonus", "InviteeBonus", "LowBalanceThreshold":
		return auditAmountOption
	case "ChannelDisableThreshold":
		return auditNumberOption
	case config.DisplayCurrencyOption, model.LogRetentionOption, "EmailDomainWhitelist", "SMTPServer", "SMTPFrom", "SMTPAccount", "SMTPToken",
		"Notice", "About", "HomePageContent", "Footer", "SystemName", "Logo", "ServerAddress", "GitHubClientId",
		"GitHubClientSecret", "LarkClientId", "LarkClientSecret", "OidcClientId", "OidcClientSecret", "OidcWellKnown",
		"OidcAuthorizationEndpoint", "OidcTokenEndpoint", "OidcUserinfoEndpoint", "WeChatServerAddress", "WeChatServerToken",
		"WeChatAccountQRCodeImageURL", "MessagePusherAddress", "MessagePusherToken", "TurnstileSiteKey", "TurnstileSecretKey",
		"GroupRatio", "TopUpLink", "ChatLink":
		return auditOptionNameOnly
	default:
		return auditUnknownOption
	}
}

func auditOptionSnapshot(key string, kind auditOptionKind) *model.AuditSnapshot {
	if kind == auditOptionNameOnly || kind == auditUnknownOption {
		return nil
	}
	config.OptionMapRWMutex.RLock()
	value := config.OptionMap[key]
	config.OptionMapRWMutex.RUnlock()
	switch kind {
	case auditBooleanOption:
		if value == "true" || value == "false" {
			enabled := value == "true"
			return &model.AuditSnapshot{Enabled: &enabled}
		}
	case auditIntegerOption:
		if number, err := strconv.ParseInt(value, 10, 64); err == nil {
			return &model.AuditSnapshot{IntegerValue: &number}
		}
	case auditAmountOption:
		if amount, err := money.Parse(value); err == nil && amount >= 0 {
			return &model.AuditSnapshot{Amount: &amount}
		}
	case auditNumberOption:
		if number, err := strconv.ParseFloat(value, 64); err == nil && !math.IsNaN(number) && !math.IsInf(number, 0) {
			return &model.AuditSnapshot{NumberValue: &number}
		}
	}
	return nil
}
