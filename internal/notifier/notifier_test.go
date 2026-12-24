package notifier_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"unicode/utf16"

	"pushrss/internal/notifier"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(status int, body any, headers map[string]string) *http.Response {
	b, _ := json.Marshal(body)
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(string(b))),
	}
}

func TestPublicURLSSRF(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"https://example.com/feed.xml", "https://example.com/feed.xml"},
		{"HTTP://Example.COM:80/rss", "http://example.com/rss"},
		{"https://example.com:443", "https://example.com/"},
		{"https://172.15.0.1/rss", "https://172.15.0.1/rss"},
		{"https://172.32.0.1/rss", "https://172.32.0.1/rss"},
		{"https://8.8.8.8/feed", "https://8.8.8.8/feed"},
	}
	for _, tc := range valid {
		got, err := notifier.PublicURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("PublicURL(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	blocked := []string{
		"",
		"not-a-url",
		"/relative/path",
		"ftp://example.com/rss",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"https://user:pass@example.com/rss",
		"https://user@example.com/rss",
		"http://localhost/rss",
		"http://localhost./rss",
		"http://foo.localhost/rss",
		"http://printer.local/rss",
		"http://metadata.internal/rss",
		"http://127.0.0.1/rss",
		"http://127.0.0.2:8080/rss",
		"http://0.0.0.0/rss",
		"http://10.0.0.1/rss",
		"http://172.16.0.1/rss",
		"http://172.31.255.255/rss",
		"http://192.168.1.1/rss",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/rss",
		"http://[::]/rss",
		"http://[::ffff:127.0.0.1]/rss",
		"http://[fc00::1]/rss",
		"http://[fd12::1]/rss",
		"http://[fe80::1]/rss",
		"http://2130706433/rss",
		"http://0x7f000001/rss",
		"http://0177.0.0.1/rss",
		"http://127.1/rss",
	}
	for _, raw := range blocked {
		if got, err := notifier.PublicURL(raw); err == nil {
			t.Fatalf("PublicURL(%q) unexpectedly succeeded with %q", raw, got)
		}
	}
}

func TestValidateConfig(t *testing.T) {
	if _, err := notifier.ValidateConfig("serverchan", map[string]any{"sendKey": "scx-123-Abc_1-2"}); err != nil {
		t.Fatalf("expected valid serverchan config, got %v", err)
	}
	for _, bad := range []any{
		map[string]any{"sendKey": "https://evil"},
		map[string]any{"sendKey": "sctp123tabc"},
		map[string]any{"sendKey": "scx-abc-123"},
		map[string]any{},
	} {
		if _, err := notifier.ValidateConfig("serverchan", bad); err == nil {
			t.Fatalf("expected invalid serverchan config for %#v", bad)
		}
	}

	if _, err := notifier.ValidateConfigJSON("telegram", []byte(`{"botToken":"123:abc","chatId":"-123","threadId":7,"parseMode":"HTML","disablePreview":true}`)); err != nil {
		t.Fatalf("expected valid telegram JSON config, got %v", err)
	}
	for _, badJSON := range []string{
		`{"botToken":"123:abc","chatId":"-123","threadId":-1}`,
		`{"botToken":"123:abc","chatId":"-123","threadId":0}`,
		`{"botToken":"123:abc","chatId":"-123","threadId":1.5}`,
		`{"botToken":"123:abc","chatId":"-123","parseMode":"Markdown"}`,
		`{"botToken":"bad","chatId":"-123"}`,
		`{"botToken":"123:abc","chatId":"bad chat"}`,
		`{}`,
	} {
		if _, err := notifier.ValidateConfigJSON("telegram", []byte(badJSON)); err == nil {
			t.Fatalf("expected invalid telegram config for %s", badJSON)
		}
	}
}

func TestNotifierProtocolContract(t *testing.T) {
	ctx := t.Context()
	tgConfig := map[string]any{"botToken": "1:test", "chatId": "@test"}
	msg := notifier.NotificationMessage{Title: "a_*<>&", Body: "内容"}

	// Telegram status & response matrix.
	tgCases := []struct {
		status  int
		body    any
		outcome string
	}{
		{400, map[string]any{"ok": false, "description": "1:test"}, notifier.OutcomeRejected},
		{401, map[string]any{}, notifier.OutcomeRejected},
		{500, map[string]any{}, notifier.OutcomeUnknown},
		{200, map[string]any{}, notifier.OutcomeUnknown},
		{200, map[string]any{"ok": false}, notifier.OutcomeRejected},
	}
	for _, tc := range tgCases {
		reg, _ := notifier.NewRegistry(notifier.Options{
			Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return jsonResponse(tc.status, tc.body, nil), nil
			})},
		})
		res := reg.Send(ctx, "telegram", tgConfig, msg)
		if res.OK || res.Outcome != tc.outcome || res.Retryable || strings.Contains(res.Error, "1:test") {
			t.Fatalf("tg case status=%d unexpected result: %+v", tc.status, res)
		}
	}

	// Server酱 Max status & response matrix.
	scConfig := map[string]any{"sendKey": "scx-1-SecretKey"}
	scCases := []struct {
		status  int
		body    any
		outcome string
	}{
		{400, map[string]any{"code": "invalid_body", "message": "scx-1-SecretKey"}, notifier.OutcomeRejected},
		{401, map[string]any{"code": "invalid_key"}, notifier.OutcomeRejected},
		{403, map[string]any{"code": "host_mismatch"}, notifier.OutcomeRejected},
		{500, map[string]any{}, notifier.OutcomeUnknown},
		{200, map[string]any{}, notifier.OutcomeUnknown},
		{200, map[string]any{"code": "invalid_title"}, notifier.OutcomeRejected},
	}
	for _, tc := range scCases {
		reg, _ := notifier.NewRegistry(notifier.Options{
			Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != "https://1.max.ft07.com/v1/send" {
					t.Fatalf("unexpected url: %s", r.URL.String())
				}
				if strings.Contains(r.URL.String(), "SecretKey") {
					t.Fatalf("URL leaked sendKey: %s", r.URL.String())
				}
				if r.Header.Get("Authorization") != "Bearer scx-1-SecretKey" {
					t.Fatalf("unexpected auth header: %q", r.Header.Get("Authorization"))
				}
				return jsonResponse(tc.status, tc.body, nil), nil
			})},
		})
		res := reg.Send(ctx, "serverchan", scConfig, msg)
		if res.OK || res.Outcome != tc.outcome || res.Retryable || strings.Contains(res.Error, "SecretKey") {
			t.Fatalf("sc case status=%d unexpected result: %+v", tc.status, res)
		}
	}

	// Server酱 Max success.
	scOKReg, _ := notifier.NewRegistry(notifier.Options{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return jsonResponse(200, map[string]any{"pushid": "401", "message_id": "401"}, nil), nil
		})},
	})
	scSent := scOKReg.Send(ctx, "serverchan", scConfig, msg)
	if !scSent.OK || scSent.ExternalMessageID != "401" {
		t.Fatalf("expected serverchan success with id 401, got %+v", scSent)
	}

	// Server酱 Max 429 Retry-After.
	scLimitReg, _ := notifier.NewRegistry(notifier.Options{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 429,
				Header:     http.Header{"Retry-After": []string{"120"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})},
	})
	limitRes := scLimitReg.Send(ctx, "serverchan", map[string]any{"sendKey": "scx-1-abc"}, msg)
	if limitRes.OK || !limitRes.Retryable || limitRes.RetryAfterSeconds == nil || *limitRes.RetryAfterSeconds != 120 {
		t.Fatalf("expected retryAfter=120, got %+v", limitRes)
	}

	// Telegram parse modes: plain, HTML, MarkdownV2.
	for _, pm := range []string{"", "HTML", "MarkdownV2"} {
		reg, _ := notifier.NewRegistry(notifier.Options{
			Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				raw, _ := io.ReadAll(r.Body)
				var payload map[string]any
				_ = json.Unmarshal(raw, &payload)
				lpo := payload["link_preview_options"].(map[string]any)
				if lpo["is_disabled"] != false {
					t.Fatalf("expected is_disabled=false, got %v", lpo["is_disabled"])
				}
				switch pm {
				case "":
					if _, exists := payload["parse_mode"]; exists {
						t.Fatalf("expected parse_mode omitted")
					}
					if payload["text"] != "a_*<>&\n\n内容" {
						t.Fatalf("unexpected plain text: %q", payload["text"])
					}
				case "HTML":
					if payload["text"] != "a_*&lt;&gt;&amp;\n\n内容" {
						t.Fatalf("unexpected HTML text: %q", payload["text"])
					}
				case "MarkdownV2":
					if payload["text"] != `a\_\*<\>&`+"\n\n内容" {
						t.Fatalf("unexpected MarkdownV2 text: %q", payload["text"])
					}
				}
				return jsonResponse(200, map[string]any{"ok": true, "result": map[string]any{"message_id": 1}}, nil), nil
			})},
		})
		cfg := map[string]any{"botToken": "1:test", "chatId": "@test", "disablePreview": false}
		if pm != "" {
			cfg["parseMode"] = pm
		}
		if res := reg.Send(ctx, "telegram", cfg, msg); !res.OK || res.ExternalMessageID != "1" {
			t.Fatalf("parseMode=%q failed: %+v", pm, res)
		}
	}

	// Timeout -> unknown.
	t.Run("timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			timeoutReg, _ := notifier.NewRegistry(notifier.Options{
				Timeout: notifier.DefaultTimeout,
				Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					<-r.Context().Done()
					return nil, r.Context().Err()
				})},
				Log: func(string, string, string, string) {},
			})
			toRes := timeoutReg.Send(t.Context(), "telegram", tgConfig, msg)
			if toRes.OK || toRes.Outcome != notifier.OutcomeUnknown || toRes.Retryable || toRes.Error != "通知请求超时，发送结果未知" {
				t.Fatalf("unexpected timeout result: %+v", toRes)
			}
		})
	})

	// Redirect -> manual (not followed), unknown outcome.
	redirectReg, _ := notifier.NewRegistry(notifier.Options{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 302,
				Header:     http.Header{"Location": []string{"https://example.com/redirect"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})},
	})
	redRes := redirectReg.Send(ctx, "telegram", tgConfig, msg)
	if redRes.OK || redRes.Outcome != notifier.OutcomeUnknown || redRes.Error != "通知服务返回重定向（HTTP 302），发送结果未知" {
		t.Fatalf("unexpected redirect result: %+v", redRes)
	}

	// Diagnostic logs must never leak credentials while preserving errno code.
	var captured []string
	brokenReg, _ := notifier.NewRegistry(notifier.Options{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, &url.Error{Op: "Post", URL: r.URL.String(), Err: syscall.ECONNRESET}
		})},
		Log: func(ch, cat, name, code string) {
			captured = append(captured, ch+"|"+cat+"|"+name+"|"+code)
		},
	})
	errRes := brokenReg.Send(ctx, "telegram", tgConfig, msg)
	if errRes.OK || errRes.Error != "通知连接失败，发送结果未知" {
		t.Fatalf("unexpected connection error result: %+v", errRes)
	}
	errSc := brokenReg.Send(ctx, "serverchan", scConfig, msg)
	if errSc.OK || errSc.Error != "通知连接失败，发送结果未知" {
		t.Fatalf("unexpected sc connection error result: %+v", errSc)
	}
	joined := strings.Join(captured, ";")
	if strings.Contains(joined, "1:test") || strings.Contains(joined, "SecretKey") {
		t.Fatalf("diagnostic log leaked credential: %s", joined)
	}
	if !strings.Contains(joined, "ECONNRESET") {
		t.Fatalf("expected ECONNRESET in diagnostic log: %s", joined)
	}
}

func TestTruncateUTF16SurrogateSafety(t *testing.T) {
	// Each 😀 is 2 UTF-16 code units. 3999 ASCII + 😀 = 4001 units -> must drop 😀 to stay <= 4000 without lone surrogate.
	input := strings.Repeat("a", 3999) + "😀tail"
	got := notifier.TruncateUTF16(input, 4000)
	units := utf16.Encode([]rune(got))
	if len(units) != 3999 {
		t.Fatalf("expected 3999 UTF-16 units, got %d", len(units))
	}
	if got != strings.Repeat("a", 3999) {
		t.Fatalf("unexpected truncated string")
	}

	// 3998 ASCII + 😀 = 4000 units -> keeps 😀.
	input2 := strings.Repeat("a", 3998) + "😀tail"
	got2 := notifier.TruncateUTF16(input2, 4000)
	if len(utf16.Encode([]rune(got2))) != 4000 || !strings.HasSuffix(got2, "😀") {
		t.Fatalf("expected emoji preserved at exact boundary 4000")
	}
}

func TestDefaultRegistryCachedAndDeliveryResultJSON(t *testing.T) {
	first := notifier.DefaultRegistry()
	second := notifier.DefaultRegistry()
	if first != second {
		t.Fatal("expected DefaultRegistry() to return cached singleton")
	}
	b, err := json.Marshal(notifier.DeliveryResult{OK: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "retryable") {
		t.Fatalf("expected retryable=false to be omitted via omitzero, got %s", b)
	}
}
