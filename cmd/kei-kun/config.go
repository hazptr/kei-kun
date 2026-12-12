package main

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/duration"
)

// Config is the process configuration, read from the environment at every start (see
// .env.example). The settings groups live in the database (ADR 0004).
type Config struct {
	Token       string
	GuildID     snowflake.ID
	DatabaseURL string
	LogLevel    slog.Level
	LogFormat   string
	// HealthFile is where the bot writes the report `kei-kun healthcheck` reads.
	HealthFile string
	// Dashboard is off unless DASHBOARD_BASE_URL is set.
	Dashboard dashboard.Config
	// Secrets are the values the log never shows (secrets); set even when LoadConfig fails.
	Secrets []string
}

type envReader struct {
	get  func(string) string
	errs []error
}

func (r *envReader) str(key, def string) string {
	if v := strings.TrimSpace(r.get(key)); v != "" {
		return v
	}
	return def
}

func (r *envReader) required(key string) string {
	v := r.str(key, "")
	if v == "" {
		r.errs = append(r.errs, fmt.Errorf("%s is required", key))
	}
	return v
}

// valueErr is err without the value it quotes: strconv's errors name their input, and a
// variable set by mistake may hold a secret. Config errors never quote a value.
func valueErr(err error) error {
	if ne, ok := errors.AsType[*strconv.NumError](err); ok {
		return ne.Err
	}
	return err
}

// parseID parses one ID: a decimal snowflake from 1 to math.MaxInt64 (the database's BIGINT).
// 0 is refused rather than read as unset, so an ID variable that is set always counts.
func parseID(s string) (snowflake.ID, error) {
	id, err := snowflake.Parse(s)
	switch {
	case err != nil:
		return 0, fmt.Errorf("not an ID: %w", valueErr(err))
	case id == 0:
		return 0, errors.New("0: not an ID (empty for none)")
	case uint64(id) > math.MaxInt64:
		return 0, fmt.Errorf("above the largest ID (%d)", int64(math.MaxInt64))
	}
	return id, nil
}

func (r *envReader) id(key string) snowflake.ID {
	v := r.str(key, "")
	if v == "" {
		return 0
	}
	id, err := parseID(v)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: %w", key, err))
	}
	return id
}

func (r *envReader) ids(key string) []snowflake.ID {
	var out []snowflake.ID
	for _, f := range strings.FieldsFunc(r.str(key, ""), func(c rune) bool { return c == ',' || c == ' ' }) {
		id, err := parseID(f)
		if err != nil {
			r.errs = append(r.errs, fmt.Errorf("%s: %w", key, err))
			continue
		}
		out = append(out, id)
	}
	return out
}

func (r *envReader) boolean(key string, def bool) bool {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("%s: want true or false: %w", key, valueErr(err)))
	}
	return b
}

func (r *envReader) integer(key string, def int) int {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		// The default keeps settings validation from reporting the variable a second time.
		r.errs = append(r.errs, fmt.Errorf("%s: want a whole number: %w", key, valueErr(err)))
		return def
	}
	return n
}

func (r *envReader) duration(key string, def time.Duration) time.Duration {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	d, err := duration.Parse(v)
	if err != nil {
		// As in integer: the default keeps validation from reporting it again. Parse's error
		// quotes the value, so it is left out.
		r.errs = append(r.errs, fmt.Errorf("%s: not a duration (like 90s, 10m, 1d)", key))
		return def
	}
	return d
}

// LoadConfig reads the process configuration through get (os.Getenv in production). The
// settings groups are read from the database; their variables only seed it (seed.go).
func LoadConfig(get func(string) string) (Config, error) {
	r := &envReader{get: get}
	c := Config{
		Token:       r.required("DISCORD_TOKEN"),
		GuildID:     r.guildID(),
		DatabaseURL: r.required("DATABASE_URL"),
		LogFormat:   r.str("LOG_FORMAT", "json"),
		HealthFile:  r.healthFile(),
	}
	if err := c.LogLevel.UnmarshalText([]byte(r.str("LOG_LEVEL", "info"))); err != nil {
		// slog's error quotes the value.
		r.errs = append(r.errs, errors.New("LOG_LEVEL: want debug, info, warn or error"))
	}
	if c.LogFormat != "json" && c.LogFormat != "text" {
		r.errs = append(r.errs, errors.New("LOG_FORMAT: want json or text"))
	}
	dash, err := dashboard.ParseConfig(dashboard.Vars{
		BaseURL:        r.str("DASHBOARD_BASE_URL", ""),
		Listen:         r.str("DASHBOARD_LISTEN", ""),
		WebDir:         r.str("DASHBOARD_WEB_DIR", ""),
		ClientSecret:   r.get("DASHBOARD_CLIENT_SECRET"), // untrimmed: ParseConfig refuses surrounding whitespace
		TrustedProxies: r.str("DASHBOARD_TRUSTED_PROXIES", ""),
		RealIPHeader:   r.get("DASHBOARD_REAL_IP_HEADER"), // untrimmed: only whitespace is an error
	})
	if err != nil {
		r.errs = append(r.errs, err)
	}
	c.Dashboard = dash
	c.Secrets = secrets(get)
	return c, errors.Join(r.errs...)
}

// secrets are the values no log may show, read through get as they are: the token, the
// dashboard's client secret and the database password.
func secrets(get func(string) string) []string {
	return []string{get("DISCORD_TOKEN"), get("DASHBOARD_CLIENT_SECRET"), dbPassword(strings.TrimSpace(get("DATABASE_URL")))}
}

// dbPassword is the password in a database URL or keyword string, "" if there is none or it
// doesn't parse (opening the database then fails, and pgx's errors leave the password out).
func dbPassword(s string) string {
	if s == "" {
		return ""
	}
	c, err := pgconn.ParseConfig(s)
	if err != nil {
		return ""
	}
	return c.Password
}

// guildID is GUILD_ID, which is required. id refuses 0 (it names no guild: every event would be
// dropped as another guild's) and IDs above the database's range.
func (r *envReader) guildID() snowflake.ID {
	if r.str("GUILD_ID", "") == "" {
		r.errs = append(r.errs, errors.New("GUILD_ID is required"))
		return 0
	}
	return r.id("GUILD_ID")
}

// CLIConfig is what `kei-kun settings` reads from the environment: the guild and the database,
// as the bot reads them. In the bot's container they are the bot's own.
type CLIConfig struct {
	GuildID     snowflake.ID
	DatabaseURL string
	// Secrets are the values the log never shows, as in Config.
	Secrets []string
}

// LoadCLIConfig reads the CLI's configuration through get.
func LoadCLIConfig(get func(string) string) (CLIConfig, error) {
	r := &envReader{get: get}
	c := CLIConfig{GuildID: r.guildID(), DatabaseURL: r.required("DATABASE_URL"), Secrets: secrets(get)}
	return c, errors.Join(r.errs...)
}

// healthFile is HEALTH_FILE, by default in the temporary directory; an absolute path, so the
// bot and the healthcheck subcommand (which reads only this) agree whatever their directory.
func (r *envReader) healthFile() string {
	v := r.str("HEALTH_FILE", filepath.Join(os.TempDir(), "kei-kun-health.json"))
	if !filepath.IsAbs(v) {
		r.errs = append(r.errs, errors.New("HEALTH_FILE: want an absolute path"))
	}
	return v
}

func loadConfigFromEnv() (Config, error) { return LoadConfig(os.Getenv) }
