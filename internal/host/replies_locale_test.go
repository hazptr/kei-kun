package host_test

import (
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// german is the shipped catalogs with a German test locale holding the host's two replies.
func german(t *testing.T) *i18n.Catalog {
	t.Helper()
	return i18ntest.Translated(t, "de", map[string]string{
		"host.error":   "Fehler. Protokolliert.",
		"host.expired": "Abgelaufen.",
	})
}

// TestRepliesTranslated: the host's replies follow the interaction's locale when only its user
// sees them, and the server's when they edit a public deferred response; an unmatched Discord
// code falls back to the server's.
func TestRepliesTranslated(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, server, locale, state, want string
	}{
		{
			"ephemeral, interaction's locale", "en", "de", "error, not acknowledged",
			`response 4 ephemeral=true "Fehler. Protokolliert."`,
		},
		{
			"not found, interaction's locale", "en", "de", "not found, button",
			`response 4 ephemeral=true "Abgelaufen."`,
		},
		{
			"unmatched Discord code, server's locale", "de", "xx-YY", "error, not acknowledged",
			`response 4 ephemeral=true "Fehler. Protokolliert."`,
		},
		{
			"Discord code not shipped, server's locale", "de", "fr", "error, deferred update",
			`response 6; CreateFollowupMessage ephemeral=true "Fehler. Protokolliert."`,
		},
		{
			"answered publicly, then error: interaction's locale", "de", "en-US", "error, answered",
			`response 4 ephemeral=false "done"; CreateFollowupMessage ephemeral=true "Error. Logged."`,
		},
		{
			"public deferral, server's locale", "de", "en-US", "error, deferred create public",
			`response 5; UpdateInteractionResponse; edit "Fehler. Protokolliert."`,
		},
		{
			"ephemeral deferral, interaction's locale", "de", "en-US", "error, deferred create ephemeral",
			`response 5 ephemeral=true ""; UpdateInteractionResponse; edit "Error. Logged."`,
		},
	}
	c := german(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := host.Config{Inline: true, Locales: i18n.NewLocales(c, core.Fixed(core.Shared{Locale: tt.server}))}
			if got := hostReply(t, cfg, tt.locale, tt.state); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

// TestRepliesFollowServerLocale: a change of shared.locale applies to the next reply.
func TestRepliesFollowServerLocale(t *testing.T) {
	t.Parallel()
	server := i18ntest.NewSharedLocale("en")
	cfg := host.Config{Inline: true, Locales: i18n.NewLocales(german(t), server)}
	const state = "error, deferred create public"
	if got, want := hostReply(t, cfg, "de", state), `response 5; UpdateInteractionResponse; edit "Error. Logged."`; got != want {
		t.Errorf("en: %s", got)
	}
	server.Set("de")
	if got, want := hostReply(t, cfg, "en-US", state), `response 5; UpdateInteractionResponse; edit "Fehler. Protokolliert."`; got != want {
		t.Errorf("after the change to de: %s", got)
	}
}

// TestRepliesPointerDeferral: a deferral whose message is a *discord.MessageCreate counts as the
// value form does, ephemeral or public, so the error reply after it is the same; the server's
// locale differs from the user's, so ephemeral (the user's) and public (the server's) differ.
func TestRepliesPointerDeferral(t *testing.T) {
	t.Parallel()
	cfg := host.Config{Inline: true, Locales: i18n.NewLocales(german(t), core.Fixed(core.Shared{Locale: "de"}))}
	for _, state := range []string{"error, deferred create ephemeral", "error, deferred create public"} {
		_, want, _ := strings.Cut(hostReply(t, cfg, "en-US", state), "; ")
		_, got, _ := strings.Cut(hostReply(t, cfg, "en-US", state+", pointer"), "; ")
		if got != want || want == "" {
			t.Errorf("%s: pointer form answered %q, want %q", state, got, want)
		}
	}
}

// quotedText matches the quoted texts of a hostReply description.
var quotedText = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// TestRepliesPseudo: every text of the host's own in en-XA comes from the catalog.
func TestRepliesPseudo(t *testing.T) {
	t.Parallel()
	cfg := host.Config{Inline: true, Locales: i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}}
	var texts []string
	for _, state := range replyStates() {
		for _, q := range quotedText.FindAllString(hostReply(t, cfg, "de", state), -1) {
			text, err := strconv.Unquote(q)
			if err != nil {
				t.Fatal(err)
			}
			if text != "" && text != "done" { // the handler's own answer
				texts = append(texts, text)
			}
		}
	}
	if len(texts) != 9 {
		t.Fatalf("%d texts, want the 9 replies: %q", len(texts), texts)
	}
	for _, text := range texts {
		if !strings.ContainsRune(text, '⟦') {
			t.Errorf("en-XA: %q not rendered by the pseudo-locale", text)
		}
	}
	i18ntest.NoEnglish(t, texts...)
}

// TestStartNeedsLocales: a guild host without Locales refuses to start; the setup host (no
// guild) answers no interaction, so it needs none.
func TestStartNeedsLocales(t *testing.T) {
	t.Parallel()
	h := host.New(host.Config{GuildID: 1, Intents: allIntents}, slog.New(slog.DiscardHandler))
	if err := h.Start(t.Context()); err == nil || err.Error() != "start: no locales" {
		t.Errorf("guild host: Start = %v", err)
	}
	setup := host.New(host.Config{}, slog.New(slog.DiscardHandler))
	if err := setup.Start(t.Context()); err != nil {
		t.Fatalf("setup host: Start = %v", err)
	}
	shutdown(t, setup)
}
