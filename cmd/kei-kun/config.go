package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/duration"
)

// Config is the process configuration, read from the environment at every start (see
// .env.example). The settings groups live in the database (ADR 0004), the server in the binding
// (ADR 0012; GUILD_ID is read by adopt alone).
type Config struct {
	Token       string
	DatabaseURL string
	LogLevel    slog.Level
	LogFormat   string
	// HealthFile is where the bot writes the report `kei-kun healthcheck` reads.
	HealthFile string
	// Dashboard is off unless DASHBOARD_BASE_URL is set.
	Dashboard dashboard.Config
	// Secrets are the values the log never shows (secretValues); set even when LoadConfig fails.
	Secrets []string
	// ExtreposAllowPrivate lets extension repositories be fetched from private network
	// addresses (EXTREPOS_ALLOW_PRIVATE_ADDRESSES).
	ExtreposAllowPrivate bool
	// AttachmentDir is where modlog keeps attachment copies (MODLOG_ATTACHMENT_DIR); "" leaves
	// copies off. No default: the directory must be a volume chosen for it (ADR 0013 §16).
	AttachmentDir string
	// OCRSocket is the image reader's Unix socket (OCR_SOCKET); "" leaves reading images off.
	OCRSocket string
	// GitHubToken is GITHUB_TOKEN, or the content of the file GITHUB_TOKEN_FILE names, trimmed;
	// "" none (ADR 0011 §3). Never logged: it is one of Secrets.
	GitHubToken string
	// RestartPolicy is the container's restart policy (RESTART_POLICY, compose feeds the same
	// value to `restart:`): "" or "no", "always", "unless-stopped", "on-failure" or
	// "on-failure:<n>". The dashboard restarts the bot only under one that starts it again
	// every time (restarts, ADR 0020 §4); on-failure:<n> is valid but doesn't.
	RestartPolicy string
}

// restarts reports whether policy starts the bot again after every exit for a restart (exit
// status 75, a failure for on-failure). on-failure:<n> is left out: Docker doesn't reset the
// restart count while the container runs, so the (n+1)th restart would leave the bot down.
func restarts(policy string) bool {
	return policy == "always" || policy == "unless-stopped" || policy == "on-failure"
}

type envReader struct {
	get  func(string) string
	errs []error
}

// restartPolicy reads RESTART_POLICY: Docker's restart policies, "" (unset) as "no".
func (r *envReader) restartPolicy() string {
	v := r.str("RESTART_POLICY", "")
	switch {
	case v == "" || v == "no" || restarts(v):
		return v
	case strings.HasPrefix(v, "on-failure:"):
		if n, err := strconv.Atoi(strings.TrimPrefix(v, "on-failure:")); err == nil && n > 0 {
			return v
		}
	}
	r.errs = append(r.errs, errors.New("RESTART_POLICY: want no, always, unless-stopped, on-failure or on-failure:<n>"))
	return ""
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
		DatabaseURL: r.required("DATABASE_URL"),
		LogFormat:   r.str("LOG_FORMAT", "json"),
		HealthFile:  r.healthFile(),

		AttachmentDir: r.absPath("MODLOG_ATTACHMENT_DIR"),
		OCRSocket:     r.absPath("OCR_SOCKET"),

		ExtreposAllowPrivate: r.boolean("EXTREPOS_ALLOW_PRIVATE_ADDRESSES", false),
		RestartPolicy:        r.restartPolicy(),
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
	c.GitHubToken = r.githubToken()
	c.Secrets = secretValues(get)
	if c.GitHubToken != "" {
		c.Secrets = append(c.Secrets, c.GitHubToken)
	}
	return c, errors.Join(r.errs...)
}

// maxTokenFile caps what is read of GITHUB_TOKEN_FILE: a token is far shorter, so more is the
// wrong file.
const maxTokenFile = 4 << 10

// errTokenFileLarge is a GITHUB_TOKEN_FILE over maxTokenFile.
var errTokenFileLarge = fmt.Errorf("over %d bytes", maxTokenFile)

// githubToken is GITHUB_TOKEN, or the content of the file GITHUB_TOKEN_FILE names (read once,
// trimmed); "" when neither is set. Both set, a file that isn't a readable regular file of at
// most maxTokenFile bytes, an empty token, or one with a byte outside printable ASCII (0x21 to
// 0x7E: no space, BOM, NUL or inner line break) is an error that quotes no value. A token that
// is read whole is returned even with an error, so it is still redacted from the log.
func (r *envReader) githubToken() string {
	token, path := r.str("GITHUB_TOKEN", ""), r.str("GITHUB_TOKEN_FILE", "")
	key := "GITHUB_TOKEN"
	switch {
	case path == "":
	case token != "":
		r.errs = append(r.errs, errors.New("GITHUB_TOKEN and GITHUB_TOKEN_FILE: set one, not both"))
		return token
	default:
		key = "GITHUB_TOKEN_FILE"
		b, err := readTokenFile(path)
		if err != nil {
			r.errs = append(r.errs, fmt.Errorf("%s: %w", key, err))
			return ""
		}
		token = strings.TrimSpace(string(b))
		if token == "" {
			r.errs = append(r.errs, fmt.Errorf("%s: the file is empty", key))
		}
	}
	if strings.IndexFunc(token, func(c rune) bool { return c < 0x21 || c > 0x7e }) >= 0 {
		r.errs = append(r.errs, fmt.Errorf("%s: the token holds a character other than printable ASCII", key))
	}
	return token
}

// readTokenFile reads the regular file at path, at most maxTokenFile bytes. It opens without
// blocking and checks the opened file, so a FIFO or a device (/dev/zero) is refused, never
// waited on or read. Errors leave the path out: it may be a token pasted into the wrong variable.
func readTokenFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // the operator names the file
	if err != nil {
		return nil, pathless(err)
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	info, err := f.Stat()
	if err != nil {
		return nil, pathless(err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxTokenFile+1))
	switch {
	case err != nil:
		return nil, pathless(err)
	case len(b) > maxTokenFile:
		return nil, errTokenFileLarge
	}
	return b, nil
}

// pathless is err without the path an *fs.PathError quotes.
func pathless(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}
	return err
}

// secretValues are the values no log may show, read through get as they are: the token, the
// dashboard's client secret and the database password.
func secretValues(get func(string) string) []string {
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

// CLIConfig is what `kei-kun settings` reads from the environment: the database, as the bot
// reads it (in the bot's container, the bot's own). The server is the database's binding.
type CLIConfig struct {
	DatabaseURL string
	// Secrets are the values the log never shows, as in Config.
	Secrets []string
}

// LoadCLIConfig reads the CLI's configuration through get.
func LoadCLIConfig(get func(string) string) (CLIConfig, error) {
	r := &envReader{get: get}
	c := CLIConfig{DatabaseURL: r.required("DATABASE_URL"), Secrets: secretValues(get)}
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

// absPath is an optional path variable: "" unset, else an absolute path, cleaned.
func (r *envReader) absPath(key string) string {
	v := r.str(key, "")
	if v == "" {
		return ""
	}
	if !filepath.IsAbs(v) {
		r.errs = append(r.errs, fmt.Errorf("%s: want an absolute path", key))
		return ""
	}
	return filepath.Clean(v)
}

func loadConfigFromEnv() (Config, error) { return LoadConfig(os.Getenv) }
