package notifier

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
)

const (
	ChannelTypeServerchan = "serverchan"
	ChannelTypeTelegram   = "telegram"

	OutcomeRejected = "rejected"
	OutcomeUnknown  = "unknown"

	DefaultTimeout        = 15 * time.Second
	maxResponseBodyBytes  = 1 << 20 // 1 MiB
	maxSafeInteger        = 9007199254740991
	maxRetryAfterSeconds  = 2147483
	telegramMaxUTF16Units = 4000
)

// ChannelTypes enumerates all supported notification channel types.
var ChannelTypes = []string{ChannelTypeServerchan, ChannelTypeTelegram}

// IsValidChannelType reports whether channelType is supported.
func IsValidChannelType(channelType string) bool {
	return channelType == ChannelTypeServerchan || channelType == ChannelTypeTelegram
}

// NotificationMessage is the unified outbound message delivered to any channel.
type NotificationMessage struct {
	Title       string  `json:"title"`
	Body        string  `json:"body"`
	FeedTitle   string  `json:"feedTitle,omitempty"`
	PublishedAt *string `json:"publishedAt,omitempty"`
	URL         string  `json:"url,omitempty"`
}

// DeliveryResult represents the outcome of sending a single notification.
type DeliveryResult struct {
	OK                bool   `json:"ok"`
	ExternalMessageID string `json:"externalMessageId,omitempty"`
	Error             string `json:"error,omitempty"`
	Retryable         bool   `json:"retryable,omitzero"`
	Outcome           string `json:"outcome,omitempty"`
	RetryAfterSeconds *int   `json:"retryAfterSeconds,omitempty"`
}

// Failure constructs a non-OK DeliveryResult.
func Failure(errMsg string, retryable bool, outcome string, retryAfterSeconds *int) DeliveryResult {
	outcome = cmp.Or(outcome, OutcomeRejected)
	return DeliveryResult{
		OK:                false,
		Error:             errMsg,
		Retryable:         retryable,
		Outcome:           outcome,
		RetryAfterSeconds: retryAfterSeconds,
	}
}

// Notifier sends notifications for a specific channel type.
type Notifier interface {
	Send(ctx context.Context, config any, message NotificationMessage) DeliveryResult
}

// NotifierFunc adapts a function to the Notifier interface.
type NotifierFunc func(ctx context.Context, config any, message NotificationMessage) DeliveryResult

// Send invokes f.
func (f NotifierFunc) Send(ctx context.Context, config any, message NotificationMessage) DeliveryResult {
	return f(ctx, config, message)
}

// ServerchanConfig holds validated Server酱 Max credentials.
type ServerchanConfig struct {
	SendKey string `json:"sendKey"`
}

// TelegramConfig holds validated Telegram Bot API credentials and options.
type TelegramConfig struct {
	BotToken       string  `json:"botToken"`
	ChatID         string  `json:"chatId"`
	ThreadID       *int64  `json:"threadId,omitempty"`
	ParseMode      *string `json:"parseMode,omitempty"`
	DisablePreview *bool   `json:"disablePreview,omitempty"`
}

var (
	serverchanKeyRe    = regexp.MustCompile(`^scx-(\d+)-[A-Za-z0-9_-]+$`)
	telegramBotTokenRe = regexp.MustCompile(`^\d+:[A-Za-z0-9_-]+$`)
	telegramChatIDRe   = regexp.MustCompile(`^(?:-?\d+|@[A-Za-z0-9_]+)$`)
	safeErrCodeRe      = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,31}$`)
	markdownV2EscapeRe = regexp.MustCompile(`[_*\[\]()~` + "`" + `>#+\-=|{}.!\\]`)
)

// ValidateConfig validates and normalizes a channel configuration from a struct,
// map[string]any, json.RawMessage, or []byte.
func ValidateConfig(channelType string, raw any) (any, error) {
	switch channelType {
	case ChannelTypeServerchan:
		return validateServerchan(raw)
	case ChannelTypeTelegram:
		return validateTelegram(raw)
	default:
		return nil, errors.New("渠道配置无效")
	}
}

// ValidateConfigJSON unmarshals rawJSON and validates it for channelType.
func ValidateConfigJSON(channelType string, rawJSON []byte) (any, error) {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, errors.New("渠道配置无效")
	}
	return ValidateConfig(channelType, m)
}

func validateServerchan(raw any) (ServerchanConfig, error) {
	switch v := raw.(type) {
	case ServerchanConfig:
		if !serverchanKeyRe.MatchString(v.SendKey) {
			return ServerchanConfig{}, errors.New("渠道配置无效")
		}
		return v, nil
	case *ServerchanConfig:
		if v == nil || !serverchanKeyRe.MatchString(v.SendKey) {
			return ServerchanConfig{}, errors.New("渠道配置无效")
		}
		return *v, nil
	case []byte:
		res, err := ValidateConfigJSON(ChannelTypeServerchan, v)
		if err != nil {
			return ServerchanConfig{}, err
		}
		return res.(ServerchanConfig), nil
	case json.RawMessage:
		res, err := ValidateConfigJSON(ChannelTypeServerchan, v)
		if err != nil {
			return ServerchanConfig{}, err
		}
		return res.(ServerchanConfig), nil
	case map[string]any:
		sendKey, ok := v["sendKey"].(string)
		if !ok || !serverchanKeyRe.MatchString(sendKey) {
			return ServerchanConfig{}, errors.New("渠道配置无效")
		}
		return ServerchanConfig{SendKey: sendKey}, nil
	default:
		return ServerchanConfig{}, errors.New("渠道配置无效")
	}
}

func validateTelegram(raw any) (TelegramConfig, error) {
	switch v := raw.(type) {
	case TelegramConfig:
		return checkTelegramStruct(v)
	case *TelegramConfig:
		if v == nil {
			return TelegramConfig{}, errors.New("渠道配置无效")
		}
		return checkTelegramStruct(*v)
	case []byte:
		res, err := ValidateConfigJSON(ChannelTypeTelegram, v)
		if err != nil {
			return TelegramConfig{}, err
		}
		return res.(TelegramConfig), nil
	case json.RawMessage:
		res, err := ValidateConfigJSON(ChannelTypeTelegram, v)
		if err != nil {
			return TelegramConfig{}, err
		}
		return res.(TelegramConfig), nil
	case map[string]any:
		botToken, ok := v["botToken"].(string)
		if !ok {
			return TelegramConfig{}, errors.New("渠道配置无效")
		}
		chatID, ok := v["chatId"].(string)
		if !ok {
			return TelegramConfig{}, errors.New("渠道配置无效")
		}
		cfg := TelegramConfig{
			BotToken: botToken,
			ChatID:   chatID,
		}
		if rawThread, exists := v["threadId"]; exists && rawThread != nil {
			tid, ok := parsePositiveSafeInt(rawThread)
			if !ok {
				return TelegramConfig{}, errors.New("渠道配置无效")
			}
			cfg.ThreadID = &tid
		}
		if rawMode, exists := v["parseMode"]; exists && rawMode != nil {
			pm, ok := rawMode.(string)
			if !ok || (pm != "HTML" && pm != "MarkdownV2") {
				return TelegramConfig{}, errors.New("渠道配置无效")
			}
			cfg.ParseMode = &pm
		}
		if rawDisable, exists := v["disablePreview"]; exists && rawDisable != nil {
			dp, ok := rawDisable.(bool)
			if !ok {
				return TelegramConfig{}, errors.New("渠道配置无效")
			}
			cfg.DisablePreview = &dp
		}
		return checkTelegramStruct(cfg)
	default:
		return TelegramConfig{}, errors.New("渠道配置无效")
	}
}

func checkTelegramStruct(cfg TelegramConfig) (TelegramConfig, error) {
	if !telegramBotTokenRe.MatchString(cfg.BotToken) || !telegramChatIDRe.MatchString(cfg.ChatID) {
		return TelegramConfig{}, errors.New("渠道配置无效")
	}
	if cfg.ThreadID != nil && (*cfg.ThreadID <= 0 || *cfg.ThreadID > maxSafeInteger) {
		return TelegramConfig{}, errors.New("渠道配置无效")
	}
	if cfg.ParseMode != nil && *cfg.ParseMode != "HTML" && *cfg.ParseMode != "MarkdownV2" {
		return TelegramConfig{}, errors.New("渠道配置无效")
	}
	return cfg, nil
}

// DiagnosticLogger receives credential-free outbound failure diagnostics.
type DiagnosticLogger func(channel, category, errName, errCode string)

// Options configures a notifier Registry.
type Options struct {
	Client  *http.Client
	Timeout time.Duration
	Log     DiagnosticLogger
}

// Registry provides built-in Server酱 Max and Telegram notifiers.
type Registry struct {
	client  *http.Client
	timeout time.Duration
	log     DiagnosticLogger
}

// NewRegistry creates a notifier Registry with the given options.
func NewRegistry(opts Options) (*Registry, error) {
	timeout := cmp.Or(opts.Timeout, DefaultTimeout)
	if timeout < 0 {
		return nil, errors.New("通知超时参数无效")
	}
	var transport http.RoundTripper
	if opts.Client != nil {
		transport = opts.Client.Transport
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	logFn := opts.Log
	if logFn == nil {
		logFn = func(channel, category, errName, errCode string) {
			attrs := []any{"channel", channel, "category", category, "name", errName}
			if errCode != "" {
				attrs = append(attrs, "code", errCode)
			}
			slog.Error("通知出站请求失败", attrs...)
		}
	}
	return &Registry{
		client:  client,
		timeout: timeout,
		log:     logFn,
	}, nil
}

var defaultRegistry = sync.OnceValue(func() *Registry {
	reg, _ := NewRegistry(Options{})
	return reg
})

// DefaultRegistry returns a shared Registry with default timeout and HTTP transport.
func DefaultRegistry() *Registry {
	return defaultRegistry()
}

// Map returns a map of ChannelType -> Notifier for all built-in channels.
func (r *Registry) Map() map[string]Notifier {
	return map[string]Notifier{
		ChannelTypeServerchan: NotifierFunc(func(ctx context.Context, cfg any, msg NotificationMessage) DeliveryResult {
			return r.Send(ctx, ChannelTypeServerchan, cfg, msg)
		}),
		ChannelTypeTelegram: NotifierFunc(func(ctx context.Context, cfg any, msg NotificationMessage) DeliveryResult {
			return r.Send(ctx, ChannelTypeTelegram, cfg, msg)
		}),
	}
}

// Send dispatches message via channelType using config.
func (r *Registry) Send(ctx context.Context, channelType string, config any, message NotificationMessage) DeliveryResult {
	validated, err := ValidateConfig(channelType, config)
	if err != nil {
		return Failure("渠道配置无效", false, OutcomeRejected, nil)
	}
	if strings.TrimSpace(message.Title) == "" {
		return Failure("通知标题为空", false, OutcomeRejected, nil)
	}

	var (
		endpoint string
		payload  any
		headers  = http.Header{"Content-Type": []string{"application/json"}}
	)

	text := joinNonEmpty("\n\n", message.Title, message.Body, message.URL)

	switch c := validated.(type) {
	case ServerchanConfig:
		m := serverchanKeyRe.FindStringSubmatch(c.SendKey)
		uid := m[1]
		endpoint = fmt.Sprintf("https://%s.max.ft07.com/v1/send", uid)
		headers.Set("Authorization", "Bearer "+c.SendKey)
		payload = map[string]any{
			"title": message.Title,
			"desp":  joinNonEmpty("\n\n", message.Body, message.URL),
		}
	case TelegramConfig:
		safe := TruncateUTF16(text, telegramMaxUTF16Units)
		if c.ParseMode != nil {
			switch *c.ParseMode {
			case "HTML":
				safe = EscapeTelegramHTML(safe)
			case "MarkdownV2":
				safe = EscapeTelegramMarkdownV2(safe)
			}
		}
		endpoint = fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", c.BotToken)
		disablePreview := true
		if c.DisablePreview != nil {
			disablePreview = *c.DisablePreview
		}
		bodyMap := map[string]any{
			"chat_id":              c.ChatID,
			"text":                 safe,
			"link_preview_options": map[string]bool{"is_disabled": disablePreview},
		}
		if c.ThreadID != nil {
			bodyMap["message_thread_id"] = *c.ThreadID
		}
		if c.ParseMode != nil {
			bodyMap["parse_mode"] = *c.ParseMode
		}
		payload = bodyMap
	default:
		return Failure("渠道配置无效", false, OutcomeRejected, nil)
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return Failure("通知请求序列化失败", false, OutcomeRejected, nil)
	}

	reqCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return Failure("通知请求构建失败", false, OutcomeRejected, nil)
	}
	req.Header = headers

	resp, err := r.client.Do(req)
	if err != nil {
		timedOut := errors.Is(reqCtx.Err(), context.DeadlineExceeded) || isTimeoutError(err)
		category := "connection"
		if timedOut {
			category = "timeout"
		}
		errName, errCode := diagnoseError(err, timedOut)
		r.log(channelType, category, errName, errCode)
		if timedOut {
			return Failure("通知请求超时，发送结果未知", false, OutcomeUnknown, nil)
		}
		return Failure("通知连接失败，发送结果未知", false, OutcomeUnknown, nil)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return Failure(
			fmt.Sprintf("通知服务返回重定向（HTTP %d），发送结果未知", resp.StatusCode),
			false,
			OutcomeUnknown,
			nil,
		)
	}

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	data := parseJSONObject(respBytes)

	limited := resp.StatusCode == http.StatusTooManyRequests
	if !limited && channelType == ChannelTypeTelegram {
		if code, ok := asInt64(data["error_code"]); ok && code == 429 {
			limited = true
		}
	}
	if limited {
		var retryAfter *int
		var rawRetry any
		if channelType == ChannelTypeTelegram {
			if params, ok := data["parameters"].(map[string]any); ok {
				rawRetry = params["retry_after"]
			}
		}
		if rawRetry == nil {
			if hdr := strings.TrimSpace(resp.Header.Get("Retry-After")); hdr != "" {
				rawRetry = hdr
			}
		}
		if sec, ok := parseRetryAfterSeconds(rawRetry); ok {
			retryAfter = &sec
		}
		return Failure("通知渠道限流", true, OutcomeRejected, retryAfter)
	}

	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout {
		return Failure("通知服务异常，发送结果未知", false, OutcomeUnknown, nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Failure(fmt.Sprintf("通知服务 HTTP %d", resp.StatusCode), false, OutcomeRejected, nil)
	}

	if channelType == ChannelTypeServerchan {
		idVal := data["message_id"]
		if idVal == nil {
			idVal = data["pushid"]
		}
		if extID, ok := extractExternalID(idVal); ok {
			return DeliveryResult{OK: true, ExternalMessageID: extID}
		}
		if code, ok := data["code"].(string); ok && len(code) > 0 {
			return Failure("通知渠道拒绝请求", false, OutcomeRejected, nil)
		}
		return Failure("通知响应无效，发送结果未知", false, OutcomeUnknown, nil)
	}

	// Telegram response handling
	if okVal, _ := data["ok"].(bool); okVal {
		if resultMap, ok := data["result"].(map[string]any); ok {
			if msgID, ok := asSafeInt(resultMap["message_id"]); ok {
				return DeliveryResult{OK: true, ExternalMessageID: strconv.FormatInt(msgID, 10)}
			}
		}
	}
	if okVal, exists := data["ok"].(bool); exists && !okVal {
		return Failure("通知渠道拒绝请求", false, OutcomeRejected, nil)
	}
	return Failure("通知响应无效，发送结果未知", false, OutcomeUnknown, nil)
}

// TruncateUTF16 truncates s so its UTF-16 code unit length does not exceed maxUnits,
// never splitting a surrogate pair.
func TruncateUTF16(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}
	units := 0
	for i, r := range s {
		r1, r2 := utf16.EncodeRune(r)
		runeUnits := 1
		if r1 != 0xFFFD || r2 != 0xFFFD {
			runeUnits = 2
		}
		if units+runeUnits > maxUnits {
			return s[:i]
		}
		units += runeUnits
	}
	return s
}

// EscapeTelegramHTML escapes &, <, > for Telegram HTML parse_mode.
func EscapeTelegramHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// EscapeTelegramMarkdownV2 escapes reserved MarkdownV2 characters.
func EscapeTelegramMarkdownV2(s string) string {
	return markdownV2EscapeRe.ReplaceAllString(s, `\$0`)
}

func joinNonEmpty(sep string, parts ...string) string {
	nonEmpty := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	return strings.Join(nonEmpty, sep)
}

func parseJSONObject(raw []byte) map[string]any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func parsePositiveSafeInt(v any) (int64, bool) {
	n, ok := asSafeInt(v)
	return n, ok && n > 0
}

func asSafeInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), int64(n) >= -maxSafeInteger && int64(n) <= maxSafeInteger
	case int64:
		return n, n >= -maxSafeInteger && n <= maxSafeInteger
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, false
		}
		i := int64(n)
		return i, i >= -maxSafeInteger && i <= maxSafeInteger
	case json.Number:
		s := n.String()
		if strings.ContainsAny(s, ".eE") {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
				return 0, false
			}
			i := int64(f)
			return i, i >= -maxSafeInteger && i <= maxSafeInteger
		}
		i, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return 0, false
		}
		return i, i >= -maxSafeInteger && i <= maxSafeInteger
	default:
		return 0, false
	}
}

func asInt64(v any) (int64, bool) {
	return asSafeInt(v)
}

func extractExternalID(v any) (string, bool) {
	switch val := v.(type) {
	case string:
		t := strings.TrimSpace(val)
		return t, len(t) > 0
	default:
		if n, ok := asSafeInt(v); ok {
			return strconv.FormatInt(n, 10), true
		}
		return "", false
	}
}

func parseRetryAfterSeconds(raw any) (int, bool) {
	if raw == nil {
		return 0, false
	}
	var f float64
	switch v := raw.(type) {
	case json.Number:
		var err error
		f, err = v.Float64()
		if err != nil {
			return 0, false
		}
	case float64:
		f = v
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	case string:
		var err error
		f, err = strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > maxRetryAfterSeconds {
		return 0, false
	}
	return int(math.Ceil(f)), true
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	netErr, ok := errors.AsType[net.Error](err)
	return ok && netErr.Timeout()
}

// diagnoseError extracts a fixed error name and safe POSIX errno code without
// ever exposing error message strings (which may contain credentials/URLs).
func diagnoseError(err error, timedOut bool) (name string, code string) {
	if timedOut {
		name = "AbortError"
	} else {
		name = "Error"
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		c := errnoCodeName(errno)
		if safeErrCodeRe.MatchString(c) {
			code = c
		}
	}
	return name, code
}

func errnoCodeName(e syscall.Errno) string {
	switch e {
	case syscall.ECONNRESET:
		return "ECONNRESET"
	case syscall.ECONNREFUSED:
		return "ECONNREFUSED"
	case syscall.ETIMEDOUT:
		return "ETIMEDOUT"
	case syscall.EHOSTUNREACH:
		return "EHOSTUNREACH"
	case syscall.ENETUNREACH:
		return "ENETUNREACH"
	case syscall.EPIPE:
		return "EPIPE"
	case syscall.ECONNABORTED:
		return "ECONNABORTED"
	default:
		return ""
	}
}
