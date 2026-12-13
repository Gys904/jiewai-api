package model

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/idna"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"jiewai-api/common/config"
)

const (
	serverAddressOption      = "ServerAddress"
	githubOAuthEnabledOption = "GitHubOAuthEnabled"
	githubClientIDOption     = "GitHubClientId"
	githubClientSecretOption = "GitHubClientSecret"
	googleOAuthEnabledOption = "GoogleOAuthEnabled"
	googleClientIDOption     = "GoogleClientId"
	googleClientSecretOption = "GoogleClientSecret"
)

var (
	oauthOptionKeys = []string{
		serverAddressOption,
		githubOAuthEnabledOption, githubClientIDOption, githubClientSecretOption,
		googleOAuthEnabledOption, googleClientIDOption, googleClientSecretOption,
	}
	githubOAuthOptionKeys = oauthProviderOptionKeys{"github", githubOAuthEnabledOption, githubClientIDOption, githubClientSecretOption}
	googleOAuthOptionKeys = oauthProviderOptionKeys{"google", googleOAuthEnabledOption, googleClientIDOption, googleClientSecretOption}
	oauthOptionWriteMu    sync.Mutex

	errOAuthSwitch       = errors.New("第三方登录开关必须为 true 或 false。")
	errOAuthEnable       = errors.New("启用第三方登录前，请填写客户端 ID 和客户端密钥，并配置有效的站点地址。")
	errOAuthDisableFirst = errors.New("请先关闭对应的第三方登录，再清空客户端 ID 或客户端密钥。")
	errOAuthAddress      = errors.New("启用了第三方登录，站点地址必须为 HTTPS 源地址或 HTTP 回环源地址，不得包含凭据、路径、查询参数或片段。")
	errOAuthSave         = errors.New("无法保存第三方登录设置，请重试。")
	errOAuthLoad         = errors.New("could not load OAuth settings")
	errSiteOriginLoad    = errors.New("could not load site origin")
)

type OAuthSettings struct {
	Enabled      bool
	ClientID     string
	ClientSecret string `json:"-"`
	Origin       string
	RedirectURI  string
}

func (s OAuthSettings) Ready() bool {
	return s.Enabled && s.ClientID != "" && s.ClientSecret != "" && s.Origin != "" && s.RedirectURI != ""
}

type oauthProviderOptionKeys struct {
	provider, enabled, clientID, clientSecret string
}

func (keys oauthProviderOptionKeys) settings(options map[string]string) OAuthSettings {
	s := OAuthSettings{
		Enabled:      options[keys.enabled] == "true",
		ClientID:     strings.TrimSpace(options[keys.clientID]),
		ClientSecret: strings.TrimSpace(options[keys.clientSecret]),
		Origin:       normalizeOAuthOrigin(options[serverAddressOption]),
	}
	if s.Origin != "" {
		s.RedirectURI = s.Origin + "/oauth/" + keys.provider
	}
	return s
}

// LoadOAuthSettings reads the primary options table in one statement. Neither
// authorization start nor finish can rely on the asynchronously refreshed cache.
func LoadOAuthSettings(ctx context.Context, provider string) (OAuthSettings, error) {
	var keys oauthProviderOptionKeys
	switch provider {
	case "github":
		keys = githubOAuthOptionKeys
	case "google":
		keys = googleOAuthOptionKeys
	default:
		return OAuthSettings{}, errors.New("unsupported OAuth provider")
	}
	if DB == nil {
		return OAuthSettings{}, errOAuthLoad
	}
	options, err := readOAuthOptionValues(credentialDB(DB).WithContext(ctx), []string{serverAddressOption, keys.enabled, keys.clientID, keys.clientSecret})
	if err != nil {
		if ctx.Err() != nil {
			return OAuthSettings{}, ctx.Err()
		}
		return OAuthSettings{}, errOAuthLoad
	}
	return keys.settings(options), nil
}

// LoadWebChatOrigin reads only the saved ServerAddress, not a runtime default
// or provider credentials. An absent or invalid address has no trusted origin.
func LoadWebChatOrigin(ctx context.Context) (string, error) {
	if DB == nil {
		return "", errSiteOriginLoad
	}
	options, err := readOAuthOptionValues(credentialDB(DB).WithContext(ctx), []string{serverAddressOption})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errSiteOriginLoad
	}
	return normalizeOAuthOrigin(options[serverAddressOption]), nil
}

type OAuthProviderStatus struct {
	Ready       bool
	CallbackURL string
}

// CachedOAuthStatus returns the public OAuth fields and unrelated server address
// from one cache snapshot. The default runtime address is not an OAuth origin.
func CachedOAuthStatus() (github, google OAuthProviderStatus, serverAddress string) {
	config.OptionMapRWMutex.RLock()
	defer config.OptionMapRWMutex.RUnlock()
	gh := githubOAuthOptionKeys.settings(config.OptionMap)
	gg := googleOAuthOptionKeys.settings(config.OptionMap)
	return OAuthProviderStatus{gh.Ready(), gh.RedirectURI}, OAuthProviderStatus{gg.Ready(), gg.RedirectURI}, config.ServerAddress
}

type oauthOptionValues map[string]string

func isOAuthOption(key string) bool {
	for _, candidate := range oauthOptionKeys {
		if key == candidate {
			return true
		}
	}
	return false
}

func readOAuthOptionValues(db *gorm.DB, keys []string) (oauthOptionValues, error) {
	values := make([]any, len(keys))
	for i, key := range keys {
		values[i] = key
	}
	var rows []Option
	if err := db.Where(clause.IN{Column: "key", Values: values}).Find(&rows).Error; err != nil {
		return nil, err
	}
	options := make(oauthOptionValues, len(rows))
	for _, row := range rows {
		options[row.Key] = row.Value
	}
	return options, nil
}

func updateOAuthOption(key, value string) error {
	oauthOptionWriteMu.Lock()
	defer oauthOptionWriteMu.Unlock()
	options, err := writeOAuthOption(DB, key, value)
	if err != nil {
		return err
	}
	options.publish()
	return nil
}

func writeOAuthOption(db *gorm.DB, key, value string) (oauthOptionValues, error) {
	switch key {
	case githubOAuthEnabledOption, googleOAuthEnabledOption:
		if value != "true" && value != "false" {
			return nil, errOAuthSwitch
		}
	case githubClientIDOption, githubClientSecretOption, googleClientIDOption, googleClientSecretOption:
		value = strings.TrimSpace(value)
	}
	var options oauthOptionValues
	err := credentialDB(db).Transaction(func(tx *gorm.DB) error {
		// The two providers share ServerAddress, so every related write takes
		// the same row lock, including address updates while both are disabled.
		if _, err := lockOptionSwitch(tx, githubOAuthEnabledOption); err != nil {
			return err
		}
		var err error
		options, err = readOAuthOptionValues(tx.Clauses(clause.Locking{Strength: "UPDATE"}), oauthOptionKeys)
		if err != nil {
			return err
		}
		options[key] = value
		if err := options.validateWrite(key); err != nil {
			return err
		}
		return tx.Save(&Option{Key: key, Value: value}).Error
	})
	switch err {
	case nil:
		return options, nil
	case errOAuthEnable, errOAuthDisableFirst, errOAuthAddress:
		return nil, err
	default:
		return nil, errOAuthSave
	}
}

func (options oauthOptionValues) validateWrite(key string) error {
	switch key {
	case githubOAuthEnabledOption, googleOAuthEnabledOption:
		keys := githubOAuthOptionKeys
		if key == googleOAuthEnabledOption {
			keys = googleOAuthOptionKeys
		}
		if options[key] == "true" && !keys.settings(options).Ready() {
			return errOAuthEnable
		}
	case githubClientIDOption, githubClientSecretOption:
		if options[githubOAuthEnabledOption] == "true" && options[key] == "" {
			return errOAuthDisableFirst
		}
	case googleClientIDOption, googleClientSecretOption:
		if options[googleOAuthEnabledOption] == "true" && options[key] == "" {
			return errOAuthDisableFirst
		}
	case serverAddressOption:
		if (options[githubOAuthEnabledOption] == "true" || options[googleOAuthEnabledOption] == "true") && normalizeOAuthOrigin(options[key]) == "" {
			return errOAuthAddress
		}
	}
	return nil
}

// The write and reload paths both hold oauthOptionWriteMu through publication.
func (options oauthOptionValues) publish() {
	config.OptionMapRWMutex.Lock()
	defer config.OptionMapRWMutex.Unlock()
	options.publishLocked()
}

func (options oauthOptionValues) publishLocked() {
	for _, key := range oauthOptionKeys {
		value, found := options[key]
		switch key {
		case githubOAuthEnabledOption, googleOAuthEnabledOption:
			if !found {
				value = "false"
			}
		case serverAddressOption:
			if found {
				config.ServerAddress = value
			}
		default:
			value = strings.TrimSpace(value)
		}
		config.OptionMap[key] = value
	}
}

var oauthHostnameProfile = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.BidiRule(), idna.VerifyDNSLength(true))

// Return the serialization a browser uses for its Origin header. An optional
// root slash is equivalent to no path; no other URL components are accepted.
func normalizeOAuthOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	if path := u.EscapedPath(); path != "" && path != "/" {
		return ""
	}
	host := u.Hostname()
	var loopback bool
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return ""
		}
		loopback = ip.IsLoopback()
		host = ip.String()
		if ip.Is4In6() {
			// Browsers serialize IPv4-mapped IPv6 using only hexadecimal groups.
			v4 := ip.As4()
			host = fmt.Sprintf("::ffff:%x:%x", binary.BigEndian.Uint16(v4[:2]), binary.BigEndian.Uint16(v4[2:]))
		}
		host = "[" + host + "]"
	} else {
		host, err = oauthHostnameProfile.ToASCII(host)
		if err != nil || host == "" {
			return ""
		}
		fqdn := strings.TrimSuffix(host, ".")
		if ip, err := netip.ParseAddr(fqdn); err == nil && ip.Is4() {
			host, loopback = ip.String(), ip.IsLoopback()
		} else {
			// Reject non-standard numeric hosts a browser might parse as IPv4.
			lastLabel := fqdn[strings.LastIndexByte(fqdn, '.')+1:]
			if strings.Trim(lastLabel, "0123456789") == "" ||
				(strings.HasPrefix(lastLabel, "0x") && strings.Trim(lastLabel[2:], "0123456789abcdef") == "") {
				return ""
			}
			loopback = fqdn == "localhost"
		}
	}
	if u.Scheme == "http" && !loopback {
		return ""
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return ""
		}
		if !(u.Scheme == "https" && n == 443 || u.Scheme == "http" && n == 80) {
			host += ":" + strconv.FormatUint(n, 10)
		}
	}
	return u.Scheme + "://" + host
}
