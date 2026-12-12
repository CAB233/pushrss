package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"pushrss/internal/notifier"
)

const (
	defaultMaxBodyBytes = 16 * 1024
	opmlMaxBodyBytes    = 512 * 1024
	maxSafeInt          = 9007199254740991
)

// APIError represents a structured HTTP error response.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return e.Message
}

func errInvalidInput() *APIError {
	return &APIError{Status: http.StatusBadRequest, Code: "INVALID_INPUT", Message: "请求参数无效"}
}

func errNotFound() *APIError {
	return &APIError{Status: http.StatusNotFound, Code: "NOT_FOUND", Message: "资源不存在"}
}

func readJSONBody(r *http.Request, allowedKeys []string, maxBytes int64) (map[string]any, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxBodyBytes
	}
	ct := r.Header.Get("Content-Type")
	mediaType := strings.TrimSpace(strings.Split(ct, ";")[0])
	if !strings.EqualFold(mediaType, "application/json") {
		return nil, &APIError{Status: http.StatusUnsupportedMediaType, Code: "JSON_REQUIRED", Message: "请使用 application/json"}
	}
	if r.Body == nil {
		return nil, errInvalidInput()
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return nil, errInvalidInput()
	}
	if int64(len(raw)) > maxBytes {
		return nil, &APIError{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "BODY_TOO_LARGE",
			Message: fmt.Sprintf("请求体超过 %d KiB", int(math.Round(float64(maxBytes)/1024))),
		}
	}
	if !utf8.Valid(raw) {
		return nil, errInvalidInput()
	}

	var parsed any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, errInvalidInput()
	}
	// Ensure no trailing tokens after the JSON object.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errInvalidInput()
	}
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, errInvalidInput()
	}

	allowed := make(map[string]struct{}, len(allowedKeys))
	for _, k := range allowedKeys {
		allowed[k] = struct{}{}
	}
	for k := range obj {
		if _, ok := allowed[k]; !ok {
			return nil, errInvalidInput()
		}
	}
	return obj, nil
}

func reqString(val any, maxLen int) (string, error) {
	if maxLen <= 0 {
		maxLen = 500
	}
	s, ok := val.(string)
	if !ok {
		return "", errInvalidInput()
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || len([]rune(s)) > maxLen {
		return "", errInvalidInput()
	}
	return trimmed, nil
}

func optTitle(val any) (string, error) {
	s, ok := val.(string)
	if !ok || len([]rune(s)) > 500 {
		return "", errInvalidInput()
	}
	return strings.TrimSpace(s), nil
}

func reqBool(val any) (bool, error) {
	b, ok := val.(bool)
	if !ok {
		return false, errInvalidInput()
	}
	return b, nil
}

func parseCheckedFeedURL(val any) (string, error) {
	text, err := reqString(val, 2048)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme == "" || u.Opaque != "" || u.Host == "" {
		return "", errInvalidInput()
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.User != nil || u.Fragment != "" || strings.Contains(text, "#") {
		return "", errInvalidInput()
	}
	pub, err := notifier.PublicURL(text)
	if err != nil {
		return "", &APIError{Status: http.StatusBadRequest, Code: "INVALID_URL", Message: err.Error()}
	}
	return pub, nil
}

func parseKeywords(val any) ([]string, error) {
	arr, ok := val.([]any)
	if !ok || len(arr) > 50 {
		return nil, errInvalidInput()
	}
	seen := make(map[string]struct{}, len(arr))
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok || len([]rune(s)) > 200 {
			return nil, errInvalidInput()
		}
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; !dup {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func parseExactInt(val any) (int64, bool) {
	switch v := val.(type) {
	case json.Number:
		s := v.String()
		if strings.ContainsAny(s, ".eE") {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
				return 0, false
			}
			i := int64(f)
			return i, i >= -maxSafeInt && i <= maxSafeInt
		}
		i, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return 0, false
		}
		return i, i >= -maxSafeInt && i <= maxSafeInt
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, false
		}
		i := int64(v)
		return i, i >= -maxSafeInt && i <= maxSafeInt
	case int:
		return int64(v), true
	case int64:
		return v, v >= -maxSafeInt && v <= maxSafeInt
	default:
		return 0, false
	}
}

func parseNotificationLimit(val any) (int, error) {
	n, ok := parseExactInt(val)
	if !ok || n < 1 || n > 10 {
		return 0, &APIError{Status: http.StatusBadRequest, Code: "INVALID_INPUT", Message: "推送数量上限须为 1–10 的整数"}
	}
	return int(n), nil
}

func parseIntervalMinutes(val any) (*int, error) {
	if val == nil {
		return nil, nil
	}
	n, ok := parseExactInt(val)
	if !ok || n < 1 || n > 10080 {
		return nil, &APIError{Status: http.StatusBadRequest, Code: "INVALID_INPUT", Message: "抓取周期须为 1–10080 的整数分钟"}
	}
	v := int(n)
	return &v, nil
}

func parseTelegramThreadID(present bool, val any, fallback *int64) (*int64, error) {
	if !present {
		return fallback, nil
	}
	if val == nil {
		return nil, nil
	}
	n, ok := parseExactInt(val)
	if !ok || n <= 0 {
		return nil, errInvalidInput()
	}
	return &n, nil
}

func parseTelegramParseMode(present bool, val any, fallback *string) (*string, error) {
	if !present {
		return fallback, nil
	}
	if val == nil {
		return nil, nil
	}
	s, ok := val.(string)
	if !ok || (s != "HTML" && s != "MarkdownV2") {
		return nil, errInvalidInput()
	}
	return &s, nil
}

func parseChannelConfig(channelType string, body map[string]any, previous any) (any, error) {
	rawTarget, hasTarget := body["target"]
	var target string
	if !hasTarget {
		switch prev := previous.(type) {
		case notifier.TelegramConfig:
			target = prev.ChatID
		case notifier.ServerchanConfig:
			target = prev.SendKey
		}
	} else {
		var err error
		target, err = reqString(rawTarget, 4096)
		if err != nil {
			return nil, err
		}
	}

	if channelType == notifier.ChannelTypeServerchan {
		cfg, err := notifier.ValidateConfig(channelType, notifier.ServerchanConfig{SendKey: target})
		if err != nil {
			return nil, errInvalidInput()
		}
		return cfg, nil
	}

	var prevTG *notifier.TelegramConfig
	if prev, ok := previous.(notifier.TelegramConfig); ok {
		prevTG = &prev
	}

	var token string
	rawToken, hasToken := body["token"]
	if !hasToken {
		if prevTG != nil {
			token = prevTG.BotToken
		}
	} else {
		var err error
		token, err = reqString(rawToken, 2048)
		if err != nil {
			return nil, err
		}
	}

	var fallbackThread *int64
	var fallbackParseMode *string
	fallbackDisablePreview := false
	if prevTG != nil {
		fallbackThread = prevTG.ThreadID
		fallbackParseMode = prevTG.ParseMode
		if prevTG.DisablePreview != nil {
			fallbackDisablePreview = *prevTG.DisablePreview
		}
	}

	rawThread, hasThread := body["threadId"]
	threadID, err := parseTelegramThreadID(hasThread, rawThread, fallbackThread)
	if err != nil {
		return nil, err
	}
	rawMode, hasMode := body["parseMode"]
	parseMode, err := parseTelegramParseMode(hasMode, rawMode, fallbackParseMode)
	if err != nil {
		return nil, err
	}
	disablePreview := fallbackDisablePreview
	if rawDisable, hasDisable := body["disablePreview"]; hasDisable {
		b, err := reqBool(rawDisable)
		if err != nil {
			return nil, err
		}
		disablePreview = b
	}

	cfg, err := notifier.ValidateConfig(channelType, notifier.TelegramConfig{
		BotToken:       token,
		ChatID:         target,
		ThreadID:       threadID,
		ParseMode:      parseMode,
		DisablePreview: &disablePreview,
	})
	if err != nil {
		return nil, errInvalidInput()
	}
	return cfg, nil
}

func isDBConflictError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "FOREIGN KEY constraint failed")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAPIError(w http.ResponseWriter, err error) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		writeJSON(w, apiErr.Status, map[string]any{
			"error": map[string]string{
				"code":    apiErr.Code,
				"message": apiErr.Message,
			},
		})
		return
	}
	if isDBConflictError(err) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]string{
				"code":    "CONFLICT",
				"message": "资源重复或关联资源已变更",
			},
		})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{
		"error": map[string]string{
			"code":    "INTERNAL_ERROR",
			"message": "操作失败，请稍后重试",
		},
	})
}
