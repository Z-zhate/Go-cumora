package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostgresDSNFromFields(t *testing.T) {
	p := PostgresConfig{
		Host:     "192.168.10.138",
		Port:     5432,
		User:     "root",
		Password: "root",
		Database: "cumora_poc",
		SSLMode:  "disable",
	}
	got := p.DSN()
	if !strings.Contains(got, "192.168.10.138:5432") {
		t.Fatalf("dsn host = %q", got)
	}
	if !strings.Contains(got, "cumora_poc") {
		t.Fatalf("dsn db = %q", got)
	}
	if !strings.HasPrefix(got, "postgres://") {
		t.Fatalf("scheme = %q", got)
	}
}

func TestPostgresURLWins(t *testing.T) {
	p := PostgresConfig{
		URL:  "postgres://other@example:6432/x?sslmode=require",
		Host: "ignored",
	}
	if p.DSN() != "postgres://other@example:6432/x?sslmode=require" {
		t.Fatalf("got %q", p.DSN())
	}
}

func TestRedisConnURL(t *testing.T) {
	r := RedisConfig{
		Host:     "192.168.10.138",
		Port:     6379,
		Password: "redis6379",
		DB:       0,
	}
	got := r.ConnURL()
	if !strings.Contains(got, "192.168.10.138:6379") {
		t.Fatalf("url = %q", got)
	}
	if !strings.HasPrefix(got, "redis://") {
		t.Fatalf("scheme = %q", got)
	}
}

func TestLoadYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := []byte(`
listen: ":9999"
postgres:
  host: "10.0.0.1"
  port: 5433
  user: "u"
  password: "p"
  database: "db"
redis:
  host: "10.0.0.2"
  port: 6380
  password: "secret"
  db: 2
`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, used, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if used != path {
		t.Fatalf("used = %q", used)
	}
	if cfg.Listen != ":9999" {
		t.Fatalf("listen = %q", cfg.Listen)
	}
	if !strings.Contains(cfg.Postgres.DSN(), "10.0.0.1:5433") {
		t.Fatalf("pg dsn = %q", cfg.Postgres.DSN())
	}
	if !strings.Contains(cfg.Redis.ConnURL(), "10.0.0.2:6380") {
		t.Fatalf("redis url = %q", cfg.Redis.ConnURL())
	}
}

func TestResolvePrefersFlagThenEnv(t *testing.T) {
	cfg := Default()
	cfg.Postgres.Host = "from-file"
	t.Setenv("MIGRATE_DATABASE_URL", "postgres://env/db")
	if got := ResolveDSN("", cfg); got != "postgres://env/db" {
		t.Fatalf("env = %q", got)
	}
	if got := ResolveDSN("postgres://flag/db", cfg); got != "postgres://flag/db" {
		t.Fatalf("flag = %q", got)
	}
}

func TestRedactURL(t *testing.T) {
	got := RedactURL("postgres://root:root@192.168.10.138:5432/cumora_poc?sslmode=disable")
	if strings.Contains(got, "root:root") {
		t.Fatalf("password leaked: %q", got)
	}
	if !strings.Contains(got, "192.168.10.138:5432") {
		t.Fatalf("host missing: %q", got)
	}
}
