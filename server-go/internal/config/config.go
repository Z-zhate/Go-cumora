// Package config loads server connection settings from a YAML file.
//
// Precedence for postgres/redis URLs (highest first):
//  1. CLI flags (-dsn / -redis)
//  2. Environment (MIGRATE_DATABASE_URL / REDIS_URL)
//  3. config.yaml fields
//  4. Built-in defaults (local docker: PG localhost:5432/cgpool, Redis localhost:6380)
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	DefaultListen         = ":8787"
	DefaultPostgresHost   = "localhost"
	DefaultPostgresPort   = 5432
	DefaultPostgresUser   = "postgres"
	DefaultPostgresPass   = "postgres"
	DefaultPostgresDB     = "cgpool"
	DefaultPostgresSSL    = "disable"
	DefaultRedisHost      = "localhost"
	DefaultRedisPort      = 6380
	DefaultRedisPassword  = ""
	DefaultRedisDB        = 0
	DefaultConfigFileName = "config.yaml"
)

// File is the on-disk YAML shape.
type File struct {
	Listen   string         `yaml:"listen"`
	Postgres PostgresConfig `yaml:"postgres"`
	Redis    RedisConfig    `yaml:"redis"`
}

type PostgresConfig struct {
	URL      string `yaml:"url"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Database string `yaml:"database"`
	SSLMode  string `yaml:"sslmode"`
}

type RedisConfig struct {
	URL      string `yaml:"url"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

// Default returns the local-docker topology (localhost PG :5432/cgpool, Redis :6380).
func Default() *File {
	return &File{
		Listen: DefaultListen,
		Postgres: PostgresConfig{
			Host:     DefaultPostgresHost,
			Port:     DefaultPostgresPort,
			User:     DefaultPostgresUser,
			Password: DefaultPostgresPass,
			Database: DefaultPostgresDB,
			SSLMode:  DefaultPostgresSSL,
		},
		Redis: RedisConfig{
			Host:     DefaultRedisHost,
			Port:     DefaultRedisPort,
			Password: DefaultRedisPassword,
			DB:       DefaultRedisDB,
		},
	}
}

// Load reads YAML from path. An empty path searches well-known locations
// and falls back to Default() if nothing is found. An explicit path that
// cannot be read is an error.
func Load(path string) (cfg *File, used string, err error) {
	explicit := strings.TrimSpace(path) != ""
	if !explicit {
		path = find()
		if path == "" {
			return Default(), "", nil
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	cfg = Default()
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, "", fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, path, nil
}

func find() string {
	candidates := []string{
		DefaultConfigFileName,
		"config.yml",
		filepath.Join("server-go", DefaultConfigFileName),
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, DefaultConfigFileName),
			filepath.Join(dir, "config.yml"),
		)
	}
	for _, c := range candidates {
		st, err := os.Stat(c)
		if err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// DSN builds a postgres connection string. `url` wins when set.
func (p PostgresConfig) DSN() string {
	if u := strings.TrimSpace(p.URL); u != "" {
		return u
	}
	host := p.Host
	if host == "" {
		host = DefaultPostgresHost
	}
	port := p.Port
	if port == 0 {
		port = DefaultPostgresPort
	}
	user := p.User
	if user == "" {
		user = DefaultPostgresUser
	}
	pass := p.Password
	if pass == "" {
		pass = DefaultPostgresPass
	}
	db := p.Database
	if db == "" {
		db = DefaultPostgresDB
	}
	ssl := p.SSLMode
	if ssl == "" {
		ssl = DefaultPostgresSSL
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, pass),
		Host:     net.JoinHostPort(host, strconv.Itoa(port)),
		Path:     "/" + db,
		RawQuery: "sslmode=" + url.QueryEscape(ssl),
	}
	return u.String()
}

// URL builds a redis connection string. `url` wins when set.
func (r RedisConfig) ConnURL() string {
	if u := strings.TrimSpace(r.URL); u != "" {
		return u
	}
	host := r.Host
	if host == "" {
		host = DefaultRedisHost
	}
	port := r.Port
	if port == 0 {
		port = DefaultRedisPort
	}
	u := url.URL{
		Scheme: "redis",
		Host:   net.JoinHostPort(host, strconv.Itoa(port)),
		Path:   "/" + strconv.Itoa(r.DB),
	}
	if r.Password != "" {
		u.User = url.UserPassword("", r.Password)
	}
	return u.String()
}

// ResolveDSN picks flag, then env, then config file.
func ResolveDSN(flagValue string, cfg *File) string {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("MIGRATE_DATABASE_URL")); v != "" {
		return v
	}
	if cfg != nil {
		return cfg.Postgres.DSN()
	}
	return Default().Postgres.DSN()
}

// ResolveRedisURL picks flag, then env, then config file.
func ResolveRedisURL(flagValue string, cfg *File) string {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("REDIS_URL")); v != "" {
		return v
	}
	if cfg != nil {
		return cfg.Redis.ConnURL()
	}
	return Default().Redis.ConnURL()
}

// ResolveListen picks flag, then ADDR env, then config file.
func ResolveListen(flagValue string, cfg *File) string {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("ADDR")); v != "" {
		return v
	}
	if cfg != nil && strings.TrimSpace(cfg.Listen) != "" {
		return cfg.Listen
	}
	return DefaultListen
}

// RedactURL hides passwords in a URL for boot logs.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Redacted()
}
