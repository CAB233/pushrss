package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"pushrss/internal/db"
)

const (
	SessionCookieName    = "pushrss_session"
	SessionMaxAgeSeconds = 7 * 24 * 60 * 60
	SessionMaxAgeMillis  = int64(SessionMaxAgeSeconds) * 1000
	sessionSigningPrefix = "PushRSS/session/v1:"
)

var sessionPayloadRe = regexp.MustCompile(`^(\d{13,})-[0-9a-f-]{36}$`)

// PasswordAuthorization encodes the admin password using UTF-8 Basic auth
// (username fixed to "admin"), matching packages/shared/auth.ts.
func PasswordAuthorization(password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+password))
}

// SessionSigningSecret derives the HMAC signing secret from masterKey and adminPassword
// so rotating either immediately invalidates existing sessions.
func SessionSigningSecret(masterKey, adminPassword string) string {
	return sessionSigningPrefix + masterKey + ":" + adminPassword
}

func validAuthorization(supplied, password string) bool {
	expected := "Bearer " + password
	if strings.HasPrefix(supplied, "Basic ") {
		expected = PasswordAuthorization(password)
	}
	actualHash := sha256.Sum256([]byte(supplied))
	expectedHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(actualHash[:], expectedHash[:]) == 1
}

// SignSessionValue creates an HMAC-SHA256 signed session cookie value for the given expiry timestamp (Unix ms).
func SignSessionValue(expiresAtMs int64, secret string) string {
	payload := fmt.Sprintf("%d-%s", expiresAtMs, db.NewUUID())
	return signPayload(payload, secret)
}

func signPayload(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func verifySignedSession(cookieVal, secret string, nowMs int64) bool {
	dot := strings.LastIndexByte(cookieVal, '.')
	if dot <= 0 || dot >= len(cookieVal)-1 {
		return false
	}
	payload := cookieVal[:dot]
	suppliedSig, err := base64.RawURLEncoding.DecodeString(cookieVal[dot+1:])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(suppliedSig, expectedSig) {
		return false
	}
	m := sessionPayloadRe.FindStringSubmatch(payload)
	if m == nil {
		return false
	}
	expiresAt, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return false
	}
	return expiresAt > nowMs
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if strings.EqualFold(r.URL.Scheme, "https") {
		return "https"
	}
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		first := strings.TrimSpace(strings.Split(proto, ",")[0])
		if strings.EqualFold(first, "https") {
			return "https"
		}
	}
	return "http"
}

func requestHost(r *http.Request) string {
	if r.Host != "" {
		return r.Host
	}
	if r.URL != nil && r.URL.Host != "" {
		return r.URL.Host
	}
	return "localhost"
}

func isLocalHostname(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	expectedOrigin := requestScheme(r) + "://" + requestHost(r)
	return origin == expectedOrigin
}

func sessionCookie(r *http.Request, value string) *http.Cookie {
	secure := requestScheme(r) == "https" || !isLocalHostname(requestHost(r))
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     "/api",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   SessionMaxAgeSeconds,
		Secure:   secure,
	}
}

func clearSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/api",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1, // Go serializes MaxAge < 0 as "Max-Age=0"
	}
}
