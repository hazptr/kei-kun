package main

import (
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/settings"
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
	if c.AttachmentDir != "" {
		t.Errorf("attachment dir %q without MODLOG_ATTACHMENT_DIR, want none", c.AttachmentDir)
	}
	if c.OCRSocket != "" {
		t.Errorf("reader socket %q without OCR_SOCKET, want none", c.OCRSocket)
	}
}

func TestLoadConfigPaths(t *testing.T) {
	t.Parallel()
	m := base()
	m["MODLOG_ATTACHMENT_DIR"] = " /data/attachments/ "
	m["OCR_SOCKET"] = "/run/ocr/ocr.sock"
	c, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.AttachmentDir != "/data/attachments" {
		t.Errorf("attachment dir %q, want /data/attachments", c.AttachmentDir)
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
// quotes it, from the bot's config, the seed readers, adopt, invite or the settings CLI.
func TestConfigErrorsQuoteNoValue(t *testing.T) {
	t.Parallel()
	const secret = "pasted-secret-value"
	m := base()
	for _, k := range []string{
		"GUILD_ID", "LOG_LEVEL", "LOG_FORMAT", "HEALTH_FILE", "MODLOG_ATTACHMENT_DIR", "OCR_SOCKET", "DASHBOARD_BASE_URL", "DASHBOARD_LISTEN",
		"DASHBOARD_WEB_DIR", "STAFF_ROLE_IDS", "EXTREPOS_ALLOW_PRIVATE_ADDRESSES", "DUPLICATE_CHANNELS", "DUPLICATE_WINDOW", "GITHUB_TOKEN_FILE",
	} {
		m[k] = secret
	}
	m["DASHBOARD_CLIENT_SECRET"] = "client-secret"
	errs := make([]string, 0, 4)
	c, err := LoadConfig(env(m))
	if err == nil {
		t.Fatal("no error")
	}
	if !slices.Contains(c.Secrets, "t") {
		t.Errorf("secrets %q without the token after an error", c.Secrets)
	}
	errs = append(errs, err.Error())
	r := &envReader{get: env(m)}
	r.ids("STAFF_ROLE_IDS")
	r.boolean("EXTREPOS_ALLOW_PRIVATE_ADDRESSES", false)
	r.integer("DUPLICATE_CHANNELS", 0)
	r.duration("DUPLICATE_WINDOW", 0)
	errs = append(errs, errors.Join(r.errs...).Error())
	if _, _, err := adopt(t.Context(), &fakeBindings{}, env(m), slog.New(slog.DiscardHandler)); err == nil {
		t.Error("adopt: no error")
	} else {
		errs = append(errs, err.Error())
	}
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

// seedAll runs every group's seed on m.
func seedAll(m map[string]string) (core.Shared, antispam.Settings, modlog.Settings, error) {
	sh, errShared := seedShared(env(m))
	_, errAccess := seedAccess(testGuild)(env(m))
	as, errAntispam := seedAntispam(env(m))
	ml, errModlog := seedModlog(env(m))
	return sh, as, ml, errors.Join(errShared, errAccess, errAntispam, errModlog)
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

// TestSeedDefaultsMatchSpecs: with no settings variables set, each group's seed is its spec's
// default, so seeding an empty environment stores the defaults.
func TestSeedDefaultsMatchSpecs(t *testing.T) {
	t.Parallel()
	sh, as, ml, err := seedAll(base())
	if err != nil {
		t.Fatal(err)
	}
	if want := settings.DefaultShared(); !reflect.DeepEqual(sh, want) {
		t.Errorf("shared = %+v, want %+v", sh, want)
	}
	if want := antispam.DefaultSettings(); !reflect.DeepEqual(as, want) {
		t.Errorf("antispam = %+v, want %+v", as, want)
	}
	if want := modlog.DefaultSettings(); !reflect.DeepEqual(ml, want) {
		t.Errorf("modlog = %+v, want %+v", ml, want)
	}
}

func TestSeedLogChannelFallback(t *testing.T) {
	t.Parallel()
	m := base()
	m["LOG_CHANNEL_ID"] = "1"
	m["LOG_CHANNEL_MOD"] = "2"
	m["STAFF_ROLE_IDS"] = "10, 11"
	sh, _, ml, err := seedAll(m)
	if err != nil {
		t.Fatal(err)
	}
	if ml.LogMessages != 1 || ml.LogMembers != 1 || ml.LogMemberUpdates != 1 || sh.Logs.Mod != 2 {
		t.Errorf("logs: %+v, mod %d", ml, sh.Logs.Mod)
	}
	ac, err := seedAccess(testGuild)(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if len(ac.StaffRoles) != 2 {
		t.Errorf("staff %v", ac.StaffRoles)
	}
}

// TestEnvSettingsDocumented: every seeded setting's variables are the ones
// docs/configuration.md gives for its group and key, and the page documents no other.
func TestEnvSettingsDocumented(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	// A row: | `VARIABLE` | `group` `key` | ...
	row := regexp.MustCompile("(?m)^\\| `([A-Z_]+)` \\| `([a-z0-9-]+)` `([a-z0-9_]+)` \\|")
	documented := map[string]string{}
	for _, m := range row.FindAllStringSubmatch(string(page), -1) {
		documented[m[1]] = m[2] + " " + m[3]
	}
	mapped := map[string]string{}
	for _, s := range envSettings() {
		mapped[s.vars[0]] = s.group + " " + s.key
	}
	if !reflect.DeepEqual(documented, mapped) {
		t.Errorf("configuration.md documents %v, envSettings maps %v", documented, mapped)
	}
	// LOG_CHANNEL_ID is the one fallback, of the four log channels.
	fallbacks := map[string][]string{
		"modlog log_messages":       {"LOG_CHANNEL_MESSAGES", "LOG_CHANNEL_ID"},
		"modlog log_members":        {"LOG_CHANNEL_MEMBERS", "LOG_CHANNEL_ID"},
		"modlog log_member_updates": {"LOG_CHANNEL_MEMBER_UPDATES", "LOG_CHANNEL_ID"},
		"shared log_mod":            {"LOG_CHANNEL_MOD", "LOG_CHANNEL_ID"},
	}
	got := map[string][]string{}
	for _, s := range envSettings() {
		if len(s.vars) > 1 {
			got[s.group+" "+s.key] = s.vars
		}
	}
	if !reflect.DeepEqual(got, fallbacks) {
		t.Errorf("settings with a fallback = %v, want %v", got, fallbacks)
	}
}

// TestSeedsReadMappedVariables: the variables each group's seed reads are exactly those
// envSettings maps to the group's keys, both ways.
func TestSeedsReadMappedVariables(t *testing.T) {
	t.Parallel()
	mapped := map[string][]string{}
	for _, s := range envSettings() {
		for _, v := range s.vars {
			if !slices.Contains(mapped[s.group], v) {
				mapped[s.group] = append(mapped[s.group], v)
			}
		}
	}
	read := map[string][]string{}
	for _, g := range settingsList(&botSettings{}, i18ntest.ShippedLocales[settings.LiteralChoice](t), testGuild) {
		get := func(k string) string {
			if !slices.Contains(read[g.name()], k) {
				read[g.name()] = append(read[g.name()], k)
			}
			return ""
		}
		if err := g.checkSeed(get); err != nil {
			t.Fatalf("%s: %v", g.name(), err)
		}
	}
	for grp := range mapped {
		slices.Sort(mapped[grp])
	}
	for grp := range read {
		slices.Sort(read[grp])
	}
	if !reflect.DeepEqual(read, mapped) {
		t.Errorf("seeds read %v, envSettings maps %v", read, mapped)
	}
}

func TestEnvVariable(t *testing.T) {
	t.Parallel()
	m := map[string]string{"LOG_CHANNEL_ID": "1", "LOG_CHANNEL_MOD": "2", "HONEYPOT_CHANNEL_ID": " ", "LOG_CHANNEL_MEMBER_UPDATES": "0"}
	for _, c := range []struct{ group, key, want string }{
		{"shared", "log_mod", "LOG_CHANNEL_MOD"},
		{"modlog", "log_members", "LOG_CHANNEL_ID"},
		{"antispam", "honeypot_channel", ""},                           // blank is unset
		{"modlog", "log_member_updates", "LOG_CHANNEL_MEMBER_UPDATES"}, // 0 counts as set: the seed refuses it
		{"antispam", "nope", ""},
	} {
		if got := envVariable(env(m), c.group, c.key); got != c.want {
			t.Errorf("envVariable(%s, %s) = %q, want %q", c.group, c.key, got, c.want)
		}
	}
}

// TestLoadConfigErrors covers every validation path of the process configuration and the
// seeds: each row breaks one variable and expects exactly one error naming it, or its setting
// key when the group's Validate rejects it.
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
		{"relative attachment dir", map[string]string{"MODLOG_ATTACHMENT_DIR": "data/attachments"}, "MODLOG_ATTACHMENT_DIR"},
		{"honeypot channel not a number", map[string]string{"HONEYPOT_CHANNEL_ID": "#spam"}, "HONEYPOT_CHANNEL_ID"},
		{"alert role not a number", map[string]string{"ANTISPAM_ALERT_ROLE_ID": "mods"}, "ANTISPAM_ALERT_ROLE_ID"},
		{"fallback log channel not a number", map[string]string{"LOG_CHANNEL_ID": "x"}, "LOG_CHANNEL_ID"},
		{"category log channel not a number", map[string]string{"LOG_CHANNEL_MOD": "x"}, "LOG_CHANNEL_MOD"},
		{"bad entry in staff roles", map[string]string{"STAFF_ROLE_IDS": "1, x 3"}, "STAFF_ROLE_IDS"},
		{"bad entry in ignored channels", map[string]string{"LOG_IGNORED_CHANNEL_IDS": "1,-2"}, "LOG_IGNORED_CHANNEL_IDS"},
		{"boolean", map[string]string{"EXTREPOS_ALLOW_PRIVATE_ADDRESSES": "maybe"}, "EXTREPOS_ALLOW_PRIVATE_ADDRESSES"},
		{"integer", map[string]string{"DUPLICATE_MIN_TEXT_LENGTH": "ten"}, "DUPLICATE_MIN_TEXT_LENGTH"},
		{"integer, not whole", map[string]string{"DUPLICATE_MIN_TEXT_LENGTH": "1.5"}, "DUPLICATE_MIN_TEXT_LENGTH"},
		{"duration", map[string]string{"MESSAGE_CACHE_TTL": "7y"}, "MESSAGE_CACHE_TTL"},
		{"duration, window", map[string]string{"DUPLICATE_WINDOW": "30"}, "DUPLICATE_WINDOW"},
		{"cache TTL zero", map[string]string{"MESSAGE_CACHE_TTL": "0s"}, "message_cache_ttl"},
		{"cache TTL negative", map[string]string{"MESSAGE_CACHE_TTL": "-1h"}, "message_cache_ttl"},
		{"honeypot action", map[string]string{"HONEYPOT_ACTION": "kick"}, "HONEYPOT_ACTION"},
		{"log level", map[string]string{"LOG_LEVEL": "loud"}, "LOG_LEVEL"},
		{"log format", map[string]string{"LOG_FORMAT": "xml"}, "LOG_FORMAT"},
		{"honeypot delete span negative", map[string]string{"HONEYPOT_DELETE_MESSAGES": "-1s"}, "honeypot_delete_messages"},
		{"honeypot delete span over 7 days", map[string]string{"HONEYPOT_DELETE_MESSAGES": "168h1s"}, "honeypot_delete_messages"},
		{"duplicate channels below 2", map[string]string{"DUPLICATE_CHANNELS": "1"}, "duplicate_channels"},
		{"duplicate timeout zero", map[string]string{"DUPLICATE_TIMEOUT": "0s"}, "duplicate_timeout"},
		{"duplicate timeout under 1s", map[string]string{"DUPLICATE_TIMEOUT": "999ms"}, "duplicate_timeout"},
		{"duplicate timeout of 28 days", map[string]string{"DUPLICATE_TIMEOUT": "672h"}, "duplicate_timeout"},
		{"duplicate window zero", map[string]string{"DUPLICATE_WINDOW": "0s"}, "duplicate_window"},
		{"duplicate text length zero", map[string]string{"DUPLICATE_MIN_TEXT_LENGTH": "0"}, "duplicate_min_text_length"},
		{"softban without history", map[string]string{"HONEYPOT_ACTION": "softban", "HONEYPOT_DELETE_MESSAGES": "0"}, "honeypot_delete_messages"},
		{"zero staff role", map[string]string{"STAFF_ROLE_IDS": "1, 0"}, "STAFF_ROLE_IDS"},
		{"zero log channel", map[string]string{"LOG_CHANNEL_MOD": "0"}, "LOG_CHANNEL_MOD"},
		{"honeypot channel above the ID range", map[string]string{"HONEYPOT_CHANNEL_ID": "9223372036854775808"}, "HONEYPOT_CHANNEL_ID"},
		{"staff role above the ID range", map[string]string{"STAFF_ROLE_IDS": "1 18446744073709551615"}, "STAFF_ROLE_IDS"},
		{"repeated staff role", map[string]string{"STAFF_ROLE_IDS": "1, 1"}, "staff_roles"},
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
		_, _, _, seedErr := seedAll(m)
		err = errors.Join(err, seedErr)
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		// LOG_CHANNEL_ID seeds two groups, which both refuse it.
		texts := map[string]bool{}
		for _, e := range leaves(err) {
			texts[e.Error()] = true
		}
		if n := len(texts); n != 1 {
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

// TestSeedAllErrorsAtOnce: a group's seed reports its unparsable variables and Validate's
// problems together.
func TestSeedAllErrorsAtOnce(t *testing.T) {
	t.Parallel()
	m := base()
	m["HONEYPOT_ACTION"] = "kick"
	m["DUPLICATE_TIMEOUT"] = "999h"
	m["DUPLICATE_WINDOW"] = "soon"
	_, err := seedAntispam(env(m))
	if n := len(leaves(err)); n != 3 {
		t.Fatalf("want 3 errors, got %d: %v", n, err)
	}
	for _, want := range []string{"HONEYPOT_ACTION", "DUPLICATE_WINDOW", "duplicate_timeout"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}

// TestLoadConfigLimits checks that the documented limits themselves are accepted.
// TestSeedDurations: seeds read durations with the settings' parser, days and weeks included.
func TestSeedDurations(t *testing.T) {
	t.Parallel()
	m := base()
	maps.Copy(m, map[string]string{
		"HONEYPOT_DELETE_MESSAGES": "1d12h", "DUPLICATE_WINDOW": "90s", "DUPLICATE_TIMEOUT": "1w2d", "MESSAGE_CACHE_TTL": "2w",
	})
	_, as, ml, err := seedAll(m)
	if err != nil {
		t.Fatal(err)
	}
	if as.HoneypotDeleteSpan != 36*time.Hour || as.Dup.Window != 90*time.Second || as.DupTimeout != 9*24*time.Hour ||
		ml.CacheTTL != 14*24*time.Hour {
		t.Errorf("seeded %v %v %v %v", as.HoneypotDeleteSpan, as.Dup.Window, as.DupTimeout, ml.CacheTTL)
	}
}

func TestLoadConfigLimits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		set  map[string]string
	}{
		{"no deleted history", map[string]string{"HONEYPOT_DELETE_MESSAGES": "0"}},
		{"7 days of history", map[string]string{"HONEYPOT_DELETE_MESSAGES": "168h"}},
		{"a week of history", map[string]string{"HONEYPOT_DELETE_MESSAGES": "1w"}},
		{"longest timeout in days", map[string]string{"DUPLICATE_TIMEOUT": "27d23h59m"}},
		{"shortest timeout", map[string]string{"DUPLICATE_TIMEOUT": "1s"}},
		{"longest timeout", map[string]string{"DUPLICATE_TIMEOUT": "671h59m"}},
		{"shortest text length", map[string]string{"DUPLICATE_MIN_TEXT_LENGTH": "1"}},
		{"two channels", map[string]string{"DUPLICATE_CHANNELS": "2"}},
		{"text log format, debug level", map[string]string{"LOG_FORMAT": "text", "LOG_LEVEL": "DEBUG"}},
		{"padded values", map[string]string{"EXTREPOS_ALLOW_PRIVATE_ADDRESSES": " 0 ", "STAFF_ROLE_IDS": " 1 ,2 "}},
		{"largest IDs", map[string]string{"HONEYPOT_CHANNEL_ID": "9223372036854775807"}},
	}
	for _, c := range cases {
		m := base()
		maps.Copy(m, c.set)
		_, cfgErr := LoadConfig(env(m))
		_, _, _, seedErr := seedAll(m)
		if err := errors.Join(cfgErr, seedErr); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
