package antispam

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// The live test runs against Discord itself, with a bot in a test server; it is skipped unless
// all of its variables are set. It bans and unbans one user, so use a throwaway account that
// isn't in the server.
const (
	envLiveToken   = "KEIKUN_TEST_LIVE_TOKEN"    // the bot's token, Ban Members in the server
	envLiveGuild   = "KEIKUN_TEST_LIVE_GUILD"    // the test server's ID
	envLiveBanUser = "KEIKUN_TEST_LIVE_BAN_USER" // the user banned and unbanned
)

// liveBans is how many ban and unban pairs the live test sends: enough to see the ban bucket's
// limit and how it refills.
const liveBans = 3

// TestLiveBanBucketHeaders records the ban route's rate-limit headers (ADR 0014 §8, slice 4a):
// Discord doesn't document the ban bucket, and the queue's ban cap and the raid estimates plan
// with one ban a second. Run with -v to see them:
//
//	KEIKUN_TEST_LIVE_TOKEN=... KEIKUN_TEST_LIVE_GUILD=... KEIKUN_TEST_LIVE_BAN_USER=... \
//		go test -run '^TestLiveBanBucketHeaders$' -count=1 -v ./internal/antispam/
func TestLiveBanBucketHeaders(t *testing.T) { //nolint:paralleltest // talks to Discord; one at a time
	token, guild, user := os.Getenv(envLiveToken), os.Getenv(envLiveGuild), os.Getenv(envLiveBanUser)
	if token == "" || guild == "" || user == "" {
		t.Skipf("%s, %s and %s not all set", envLiveToken, envLiveGuild, envLiveBanUser)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	url := fmt.Sprintf("https://discord.com/api/v10/guilds/%s/bans/%s", guild, user)
	send := func(method, body string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bot "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Audit-Log-Reason", "kei-kun live test: ban bucket headers")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		h := resp.Header
		t.Logf("%s %d: bucket %q limit %q remaining %q reset-after %q scope %q global %q retry-after %q", method,
			resp.StatusCode, h.Get("X-RateLimit-Bucket"), h.Get("X-RateLimit-Limit"), h.Get("X-RateLimit-Remaining"),
			h.Get("X-RateLimit-Reset-After"), h.Get("X-RateLimit-Scope"), h.Get("X-RateLimit-Global"), h.Get("Retry-After"))
		if resp.StatusCode == http.StatusTooManyRequests {
			t.Fatalf("%s rate limited; the headers above are the bucket's", method)
		}
		if resp.StatusCode/100 != 2 {
			t.Fatalf("%s %d, want 2xx", method, resp.StatusCode)
		}
	}
	t.Cleanup(func() { // a failure after a ban leaves the user unbanned
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, http.NoBody)
		if err != nil {
			t.Error(err)
			return
		}
		req.Header.Set("Authorization", "Bot "+token)
		resp, err := client.Do(req)
		if err != nil {
			t.Errorf("unban: %v", err)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound { // 404: not banned
			t.Errorf("unban: %d", resp.StatusCode)
		}
	})
	for range liveBans {
		send(http.MethodPut, `{"delete_message_seconds":0}`)
		send(http.MethodDelete, "")
	}
}
