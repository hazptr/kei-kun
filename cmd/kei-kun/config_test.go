package main

import (
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func base() map[string]string {
	return map[string]string{
		"DISCORD_TOKEN": "t",
		"DATABASE_URL":  "postgres://x",
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	t.Parallel()
	c, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(os.TempDir(), "kei-kun-health.json"); c.HealthFile != want {
		t.Errorf("health file %q, want %q", c.HealthFile, want)
	}
	if c.LogLevel != slog.LevelInfo || c.LogFormat != "json" {
		t.Errorf("logging: %v %q", c.LogLevel, c.LogFormat)
	}
	if c.Dashboard.On() {
		t.Errorf("dashboard on without DASHBOARD_BASE_URL: %+v", c.Dashboard)
	}
	if c.OCRSocket != "" {
		t.Errorf("reader socket %q without OCR_SOCKET, want none", c.OCRSocket)
	}
}

func TestLoadConfigPaths(t *testing.T) {
	t.Parallel()
	m := base()
	m["OCR_SOCKET"] = "/run/ocr/ocr.sock"
	c, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.OCRSocket != "/run/ocr/ocr.sock" {
		t.Errorf("reader socket %q, want /run/ocr/ocr.sock", c.OCRSocket)
	}
}

// TestLoadConfigGitHubToken: GITHUB_TOKEN as set, GITHUB_TOKEN_FILE's content read and trimmed,
// either one a secret; both set, a file that is missing, empty, over the cap or not regular (a
// FIFO is refused without waiting), or a token with a byte outside 0x21 to 0x7E, an error quoting
// neither the token nor the path.
func TestLoadConfigGitHubToken(t *testing.T) {
	t.Parallel()
	const token, fileToken = "env-token-value", "file-token-value"
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	atCap := strings.Repeat("a", maxTokenFile)
	const notRegular = "GITHUB_TOKEN_FILE: not a regular file"
	const notASCII = "the token holds a character other than printable ASCII"
	cases := []struct {
		name      string
		set       map[string]string
		want      string // the token, and a secret when not ""
		errSubstr string // "": no error
	}{
		{"none", nil, "", ""},
		{"env", map[string]string{"GITHUB_TOKEN": " " + token + " "}, token, ""},
		{"file trimmed", map[string]string{"GITHUB_TOKEN_FILE": write("token", "\n "+fileToken+" \r\n")}, fileToken, ""},
		{"both", map[string]string{"GITHUB_TOKEN": token, "GITHUB_TOKEN_FILE": write("both", fileToken)}, token, "set one, not both"},
		{"missing file", map[string]string{"GITHUB_TOKEN_FILE": filepath.Join(dir, "nope")}, "", "GITHUB_TOKEN_FILE"},
		{"empty file", map[string]string{"GITHUB_TOKEN_FILE": write("empty", " \n")}, "", "GITHUB_TOKEN_FILE: the file is empty"},
		{"file at the cap", map[string]string{"GITHUB_TOKEN_FILE": write("cap", atCap)}, atCap, ""},
		{"file over the cap", map[string]string{"GITHUB_TOKEN_FILE": write("over", atCap+"a")}, "", "GITHUB_TOKEN_FILE: over 4096 bytes"},
		{"directory", map[string]string{"GITHUB_TOKEN_FILE": dir}, "", notRegular},
		{"FIFO", map[string]string{"GITHUB_TOKEN_FILE": fifo}, "", notRegular},
		{"device", map[string]string{"GITHUB_TOKEN_FILE": "/dev/zero"}, "", notRegular},
		{"BOM", map[string]string{"GITHUB_TOKEN_FILE": write("bom", "\ufeff"+fileToken)}, "\ufeff" + fileToken, "GITHUB_TOKEN_FILE: " + notASCII},
		{"inner newline", map[string]string{"GITHUB_TOKEN_FILE": write("nl", fileToken+"\n"+fileToken)}, fileToken + "\n" + fileToken, notASCII},
		{"NUL", map[string]string{"GITHUB_TOKEN_FILE": write("nul", fileToken+"\x00")}, fileToken + "\x00", notASCII},
		{"env inner space", map[string]string{"GITHUB_TOKEN": token + " " + token}, token + " " + token, "GITHUB_TOKEN: " + notASCII},
		{"env DEL", map[string]string{"GITHUB_TOKEN": token + "\x7f"}, token + "\x7f", notASCII},
	}
	for _, c := range cases {
		m := base()
		maps.Copy(m, c.set)
		cfg, err := LoadConfig(env(m))
		if cfg.GitHubToken != c.want {
			t.Errorf("%s: token %q, want %q", c.name, cfg.GitHubToken, c.want)
		}
		if c.want != "" && !slices.Contains(cfg.Secrets, c.want) {
			t.Errorf("%s: secrets %q without the token", c.name, cfg.Secrets)
		}
		if c.want == "" && len(cfg.Secrets) != 3 {
			t.Errorf("%s: secrets %q, want the three base ones", c.name, cfg.Secrets)
		}
		switch {
		case c.errSubstr == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.errSubstr != "" && (err == nil || !strings.Contains(err.Error(), c.errSubstr)):
			t.Errorf("%s: error %v, want %q", c.name, err, c.errSubstr)
		case err != nil && (strings.Contains(err.Error(), token) || strings.Contains(err.Error(), fileToken) ||
			strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "aaaa")):
			t.Errorf("%s: error quotes a value: %v", c.name, err)
		}
	}
}

func TestLoadConfigSecrets(t *testing.T) {
	t.Parallel()
	for _, dbURL := range []string{"postgres://kei:db-pass@db/kei", "host=db user=kei password=db-pass"} {
		m := base()
		m["DATABASE_URL"] = dbURL
		m["DASHBOARD_CLIENT_SECRET"] = "client-secret"
		c, err := LoadConfig(env(m))
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"t", "client-secret", "db-pass"}; !slices.Equal(c.Secrets, want) {
			t.Errorf("%s: secrets %q, want %q", dbURL, c.Secrets, want)
		}
	}
}

// TestConfigErrorsQuoteNoValue sets every kind of variable to a secret by mistake: no error
// quotes it, from the bot's config, invite or the settings CLI.
func TestConfigErrorsQuoteNoValue(t *testing.T) {
	t.Parallel()
	const secret = "pasted-secret-value"
	m := base()
	for _, k := range []string{
		"LOG_LEVEL", "LOG_FORMAT", "HEALTH_FILE", "OCR_SOCKET", "DASHBOARD_BASE_URL", "DASHBOARD_LISTEN",
		"DASHBOARD_WEB_DIR", "EXTREPOS_ALLOW_PRIVATE_ADDRESSES", "GITHUB_TOKEN_FILE",
	} {
		m[k] = secret
	}
	m["DASHBOARD_CLIENT_SECRET"] = "client-secret"
	errs := make([]string, 0, 3)
	c, err := LoadConfig(env(m))
	if err == nil {
		t.Fatal("no error")
	}
	if !slices.Contains(c.Secrets, "t") {
		t.Errorf("secrets %q without the token after an error", c.Secrets)
	}
	errs = append(errs, err.Error())
	for _, args := range [][]string{{"invite"}, {"settings", "show"}} {
		var out, errOut strings.Builder
		if code := command(t.Context(), args, env(m), &out, &errOut, time.Now()); code != exitFailed {
			t.Errorf("%s: exit %d", args[0], code)
		}
		errs = append(errs, out.String()+errOut.String())
	}
	for _, e := range errs {
		if strings.Contains(e, secret) {
			t.Errorf("error quotes the value: %s", e)
		}
	}
}

func TestLoadConfigDashboard(t *testing.T) {
	t.Parallel()
	m := base()
	m["DASHBOARD_BASE_URL"] = "https://dash.example/"
	m["DASHBOARD_CLIENT_SECRET"] = "test-client-secret"
	m["DASHBOARD_TRUSTED_PROXIES"] = " loopback "
	m["DASHBOARD_REAL_IP_HEADER"] = "cf-connecting-ip"
	c, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if d := c.Dashboard; !d.On() || d.BaseURL != "https://dash.example" || d.Listen != "127.0.0.1:8080" || d.WebDir != "/web" {
		t.Errorf("dashboard %+v", d)
	}
	if s := c.Dashboard.String(); !strings.Contains(s, "TrustedProxies:[127.0.0.0/8,::1/128] Cf-Connecting-Ip") {
		t.Errorf("dashboard proxies %s", s)
	}
}

// leaves flattens joined errors.
func leaves(err error) []error {
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		if err == nil {
			return nil
		}
		return []error{err}
	}
	var out []error
	for _, e := range joined.Unwrap() {
		out = append(out, leaves(e)...)
	}
	return out
}

// TestLoadConfigErrors covers every validation path of the process configuration: each row
// breaks one variable and expects exactly one error naming it.
func TestLoadConfigErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		set  map[string]string // "" deletes the variable
		key  string            // the error names it
	}{
		{"token missing", map[string]string{"DISCORD_TOKEN": ""}, "DISCORD_TOKEN"},
		{"database URL missing", map[string]string{"DATABASE_URL": ""}, "DATABASE_URL"},
		{"relative health file", map[string]string{"HEALTH_FILE": "health.json"}, "HEALTH_FILE"},
		{"relative reader socket", map[string]string{"OCR_SOCKET": "ocr.sock"}, "OCR_SOCKET"},
		{"boolean", map[string]string{"EXTREPOS_ALLOW_PRIVATE_ADDRESSES": "maybe"}, "EXTREPOS_ALLOW_PRIVATE_ADDRESSES"},
		{"log level", map[string]string{"LOG_LEVEL": "loud"}, "LOG_LEVEL"},
		{"log format", map[string]string{"LOG_FORMAT": "xml"}, "LOG_FORMAT"},
		{"dashboard over http elsewhere", map[string]string{"DASHBOARD_BASE_URL": "http://dash.example", "DASHBOARD_CLIENT_SECRET": "s"}, "DASHBOARD_BASE_URL"},
		{"dashboard listen", map[string]string{"DASHBOARD_BASE_URL": "https://d.example", "DASHBOARD_LISTEN": "8080", "DASHBOARD_CLIENT_SECRET": "s"}, "DASHBOARD_LISTEN"},
		{"dashboard web dir", map[string]string{"DASHBOARD_BASE_URL": "https://d.example", "DASHBOARD_WEB_DIR": "dist", "DASHBOARD_CLIENT_SECRET": "s"}, "DASHBOARD_WEB_DIR"},
		{"dashboard without client secret", map[string]string{"DASHBOARD_BASE_URL": "https://d.example"}, "DASHBOARD_CLIENT_SECRET"},
		{"dashboard client secret padded", map[string]string{"DASHBOARD_BASE_URL": "https://d.example", "DASHBOARD_CLIENT_SECRET": "s "}, "surrounding whitespace"},
		{"dashboard trusted proxies", map[string]string{"DASHBOARD_BASE_URL": "https://d.example", "DASHBOARD_CLIENT_SECRET": "s", "DASHBOARD_TRUSTED_PROXIES": "10.0.0.0/33"}, "DASHBOARD_TRUSTED_PROXIES"},
		{"dashboard real IP header", map[string]string{"DASHBOARD_BASE_URL": "https://d.example", "DASHBOARD_CLIENT_SECRET": "s", "DASHBOARD_REAL_IP_HEADER": "X Real IP"}, "DASHBOARD_REAL_IP_HEADER"},
	}
	for _, c := range cases {
		m := base()
		for k, v := range c.set {
			if v == "" {
				delete(m, k)
				continue
			}
			m[k] = v
		}
		_, err := LoadConfig(env(m))
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		if n := len(leaves(err)); n != 1 {
			t.Errorf("%s: want exactly one error, got %d: %v", c.name, n, err)
		}
		if !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: error does not name %s: %v", c.name, c.key, err)
		}
	}
}

func TestLoadConfigAllErrorsAtOnce(t *testing.T) {
	t.Parallel()
	m := base()
	delete(m, "DISCORD_TOKEN")
	m["DATABASE_URL"] = ""
	m["LOG_FORMAT"] = "xml"
	_, err := LoadConfig(env(m))
	if err == nil {
		t.Fatal("want errors")
	}
	for _, want := range []string{"DISCORD_TOKEN", "DATABASE_URL", "LOG_FORMAT"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}

// TestLoadConfigLimits checks that the documented limits themselves are accepted.
func TestLoadConfigLimits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		set  map[string]string
	}{
		{"text log format, debug level", map[string]string{"LOG_FORMAT": "text", "LOG_LEVEL": "DEBUG"}},
		{"padded values", map[string]string{"EXTREPOS_ALLOW_PRIVATE_ADDRESSES": " 0 "}},
	}
	for _, c := range cases {
		m := base()
		maps.Copy(m, c.set)
		if _, err := LoadConfig(env(m)); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
