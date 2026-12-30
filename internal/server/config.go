package server

import (
	"os"
	"strings"
)

type Config struct {
	Addr          string
	DBPath        string
	WebDist       string
	AdminEmail    string
	AdminName     string
	AdminPassword string
	CookieSecure  bool
}

func LoadConfigFromEnv() Config {
	baseURL := os.Getenv("APTASK_BASE_URL")
	cookieSecure := strings.HasPrefix(strings.ToLower(baseURL), "https://")
	if v := strings.ToLower(os.Getenv("APTASK_COOKIE_SECURE")); v == "true" || v == "1" {
		cookieSecure = true
	} else if v == "false" || v == "0" {
		cookieSecure = false
	}

	return Config{
		Addr:          envOrDefault("APTASK_ADDR", ":8080"),
		DBPath:        envOrDefault("APTASK_DB_PATH", "./data/aptask.db"),
		WebDist:       envOrDefault("APTASK_WEB_DIST", "./web/dist"),
		AdminEmail:    envOrDefault("APTASK_ADMIN_EMAIL", "admin@example.com"),
		AdminName:     envOrDefault("APTASK_ADMIN_NAME", "Admin"),
		AdminPassword: os.Getenv("APTASK_ADMIN_PASSWORD"),
		CookieSecure:  cookieSecure,
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
