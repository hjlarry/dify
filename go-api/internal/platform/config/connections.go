package config

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// DeploymentFromEnv also accepts the split connection settings used by
// Dify 1.21.1 Compose. An explicit URL always wins over inherited defaults.
func DeploymentFromEnv() (Config, error) {
	cfg := LoadFromEnv()
	var err error
	if cfg.DatabaseURL == "" {
		cfg.DatabaseURL, err = postgresURL()
		if err != nil {
			return Config{}, err
		}
	}
	if cfg.RedisURL == "" {
		cfg.RedisURL, err = redisURL()
		if err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func address(host, port string) (string, error) {
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 || strings.ContainsAny(host, "/?#@ \t\n\r") || strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", errors.New("invalid database host or port")
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), nil
}

// DatabaseURLFromEnv is shared by the standalone migration binary.
func DatabaseURLFromEnv() (string, error) {
	if raw := os.Getenv("DATABASE_URL"); raw != "" {
		return raw, nil
	}
	return postgresURL()
}

func postgresURL() (string, error) {
	host := os.Getenv("DB_HOST")
	if host == "" {
		return "", nil
	}
	if !strings.EqualFold(envOr("DB_TYPE", "postgresql"), "postgresql") {
		return "", errors.New("the application database must be PostgreSQL")
	}
	addr, err := address(host, envOr("DB_PORT", "5432"))
	if err != nil {
		return "", err
	}
	opts, err := url.ParseQuery(strings.TrimPrefix(os.Getenv("DB_EXTRAS"), "?"))
	if err != nil {
		return "", errors.New("invalid DB_EXTRAS")
	}
	if charset := os.Getenv("DB_CHARSET"); charset != "" {
		opts.Set("client_encoding", charset)
	}
	u := url.URL{Scheme: "postgresql", Host: addr, Path: "/" + envOr("DB_DATABASE", "dify"), RawQuery: opts.Encode(), User: url.UserPassword(envOr("DB_USERNAME", "postgres"), os.Getenv("DB_PASSWORD"))}
	return u.String(), nil
}

func redisURL() (string, error) {
	if envBool("REDIS_USE_SENTINEL", false) || envBool("REDIS_USE_CLUSTERS", false) {
		return "", errors.New("configure REDIS_URL with a standalone Redis endpoint")
	}
	host := os.Getenv("REDIS_HOST")
	if host == "" {
		return "", nil
	}
	addr, err := address(host, envOr("REDIS_PORT", "6379"))
	if err != nil {
		return "", err
	}
	index, err := strconv.Atoi(envOr("REDIS_DB", "0"))
	if err != nil || index < 0 {
		return "", errors.New("invalid REDIS_DB")
	}
	u := url.URL{Scheme: "redis", Host: addr, Path: "/" + strconv.Itoa(index)}
	switch strings.ToLower(os.Getenv("REDIS_USE_SSL")) {
	case "true", "1", "t", "yes", "on":
		u.Scheme = "rediss"
	case "false", "0", "f", "no", "off", "":
	default:
		return "", errors.New("invalid REDIS_USE_SSL")
	}
	user, pass := os.Getenv("REDIS_USERNAME"), os.Getenv("REDIS_PASSWORD")
	if user != "" || pass != "" {
		u.User = url.UserPassword(user, pass)
	}
	return u.String(), nil
}
