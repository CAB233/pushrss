package config

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultHost                 = "127.0.0.1"
	DefaultPort                 = 8000
	DefaultDatabasePath         = "pushrss.db"
	DefaultFetchIntervalSeconds = 30 * 60
	DefaultCheckIntervalMinutes = 1
	DefaultWorkers              = 4
)

// Config holds the runtime configuration for PushRSS.
type Config struct {
	Host          string
	Port          int
	DatabasePath  string
	MasterKey     string
	AdminPassword string
	// FetchIntervalSeconds is non-nil only when PUSHRSS_FETCH_INTERVAL_MINUTES is explicitly set.
	// When non-nil, existing feeds without custom_interval are synchronized to this interval.
	FetchIntervalSeconds *int
	CheckInterval        time.Duration
	WebDir               string
	Workers              int
}

// EffectiveFetchIntervalSeconds returns the configured fetch interval or the default (1800s).
func (c Config) EffectiveFetchIntervalSeconds() int {
	if c.FetchIntervalSeconds != nil {
		return *c.FetchIntervalSeconds
	}
	return DefaultFetchIntervalSeconds
}

// ListenAddr returns the host:port listen address.
func (c Config) ListenAddr() string {
	return fmt.Sprintf("%s:%d", c.Host, c.Port)
}

// IsConfigured reports whether both admin password and master key are non-empty.
func (c Config) IsConfigured() bool {
	return strings.TrimSpace(c.AdminPassword) != "" && strings.TrimSpace(c.MasterKey) != ""
}

// Load reads configuration from the process environment, falling back to the
// given .env file (or ".env" in the current working directory if none is provided).
// Existing process environment variables always take precedence over .env entries.
func Load(dotenvPaths ...string) (Config, error) {
	path := ".env"
	if len(dotenvPaths) > 0 && dotenvPaths[0] != "" {
		path = dotenvPaths[0]
	}
	fileVars, err := ParseDotEnvFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	return LoadFromLookup(func(key string) (string, bool) {
		if v, ok := os.LookupEnv(key); ok {
			return v, true
		}
		if fileVars != nil {
			if v, ok := fileVars[key]; ok {
				return v, true
			}
		}
		return "", false
	})
}

// LoadFromLookup parses Config using an arbitrary environment lookup function.
func LoadFromLookup(lookup func(string) (string, bool)) (Config, error) {
	get := func(key string) string {
		v, _ := lookup(key)
		return v
	}

	host := strings.TrimSpace(get("HOST"))
	if host == "" {
		host = DefaultHost
	}

	port, err := parsePort(get("PORT"))
	if err != nil {
		return Config{}, err
	}

	databasePath := strings.TrimSpace(get("DATABASE_PATH"))
	if databasePath == "" {
		databasePath = DefaultDatabasePath
	}

	masterKey := strings.TrimSpace(get("PUSHRSS_MASTER_KEY"))

	adminPassword, ok := lookup("PUSHRSS_ADMIN_PASSWORD")
	if !ok || adminPassword == "" {
		if fallback, ok := lookup("PUSHRSS_ADMIN_TOKEN"); ok && fallback != "" {
			adminPassword = fallback
		}
	}

	fetchMinutes, err := parseOptionalMinutes(get("PUSHRSS_FETCH_INTERVAL_MINUTES"), "PUSHRSS_FETCH_INTERVAL_MINUTES")
	if err != nil {
		return Config{}, err
	}
	var fetchIntervalSeconds *int
	if fetchMinutes != nil {
		sec := *fetchMinutes * 60
		fetchIntervalSeconds = &sec
	}

	checkMinutes, err := parseOptionalMinutes(get("PUSHRSS_CHECK_INTERVAL_MINUTES"), "PUSHRSS_CHECK_INTERVAL_MINUTES")
	if err != nil {
		return Config{}, err
	}
	checkMin := DefaultCheckIntervalMinutes
	if checkMinutes != nil {
		checkMin = *checkMinutes
	}

	workers, err := parseWorkers(get("PUSHRSS_WORKERS"))
	if err != nil {
		return Config{}, err
	}

	webDir := strings.TrimSpace(get("PUSHRSS_WEB_DIR"))

	return Config{
		Host:                 host,
		Port:                 port,
		DatabasePath:         databasePath,
		MasterKey:            masterKey,
		AdminPassword:        adminPassword,
		FetchIntervalSeconds: fetchIntervalSeconds,
		CheckInterval:        time.Duration(checkMin) * time.Minute,
		WebDir:               webDir,
		Workers:              workers,
	}, nil
}

// ParseDotEnvFile parses a .env file into a key-value map.
func ParseDotEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(f)
	// Support lines up to 1 MiB.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if key == "" {
			continue
		}
		rawVal := strings.TrimSpace(line[idx+1:])
		values[key] = parseDotEnvValue(rawVal)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func parseDotEnvValue(raw string) string {
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1]
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		inner := raw[1 : len(raw)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				i++
				switch inner[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				default:
					b.WriteByte('\\')
					b.WriteByte(inner[i])
				}
				continue
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	// Strip inline comments preceded by whitespace for unquoted values.
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && i > 0 && (raw[i-1] == ' ' || raw[i-1] == '\t') {
			return strings.TrimSpace(raw[:i])
		}
	}
	return raw
}

func parsePort(raw string) (int, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return DefaultPort, nil
	}
	if !isAllDigits(text) {
		return 0, fmt.Errorf("PORT 必须是 1-65535 之间的整数")
	}
	p, err := strconv.Atoi(text)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("PORT 必须是 1-65535 之间的整数")
	}
	return p, nil
}

func parseWorkers(raw string) (int, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return DefaultWorkers, nil
	}
	if !isAllDigits(text) {
		return 0, fmt.Errorf("PUSHRSS_WORKERS 必须是正整数")
	}
	n, err := strconv.Atoi(text)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("PUSHRSS_WORKERS 必须是正整数")
	}
	return n, nil
}

func parseOptionalMinutes(raw string, name string) (*int, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, nil
	}
	if !isAllDigits(text) {
		return nil, fmt.Errorf("%s 必须是正整数分钟", name)
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	// Match TS Number.isSafeInteger(parsed * 60_000) and int overflow safety.
	const maxSafeMinutes = 9007199254740991 / 60_000
	maxIntMinutes := int64(math.MaxInt / 60)
	if err != nil || parsed <= 0 || parsed > maxSafeMinutes || parsed > maxIntMinutes {
		return nil, fmt.Errorf("%s 必须是正整数分钟", name)
	}
	val := int(parsed)
	return &val, nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
