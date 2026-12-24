package antispam

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// logBuffer is a log destination the workers and the test share.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestLogsHoldNoText: the log of a honeypot hit, its repeat, a duplicate run and its late copy names the
// member and the message, never what the message says, a file's name or the member's.
func TestLogsHoldNoText(t *testing.T) {
	t.Parallel()
	const marker = "canary"
	channels := []snowflake.ID{honeypotCh, chanA, chanB, chanC, chanA}
	text := func(n, ch int) discord.Message { return message(n, channels[ch], "Free "+marker+" for everyone") }
	file := func(n, ch int) discord.Message {
		m := message(n, channels[ch], "")
		m.Attachments = []discord.Attachment{{ID: 501, Filename: marker + ".png", URL: "https://cdn.example/" + marker + ".png", Size: 2048}}
		return m
	}
	for name, post := range map[string]func(n, ch int) discord.Message{"text": text, "file": file} {
		for _, shadow := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, shadow %v", name, shadow), func(t *testing.T) {
				t.Parallel()
				cfg := baseConfig()
				cfg.Shadow = shadow
				buf := &logBuffer{}
				h := newHarness(t, cfg, func(m *Module) {
					m.log = slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
				})
				send := func(n, ch int) {
					m := post(n, ch)
					m.Author.Username = marker + "_user"
					h.send(m)
				}
				for i := range 4 { // the run and its late copy
					send(i+1, i+1)
				}
				send(5, 0) // the hit and its repeat
				send(6, 0)

				out := buf.String()
				for msg, id := range map[string]int{
					"duplicate spam": 3, "duplicate spam, late copy": 4, "honeypot hit": 5, "honeypot hit, already acted on": 6,
				} {
					line := ""
					for l := range strings.Lines(out) {
						if strings.Contains(l, fmt.Sprintf(`"msg":%q`, msg)) {
							line = l
						}
					}
					if !strings.Contains(line, fmt.Sprintf(`"user":%d`, userID)) || !strings.Contains(line, fmt.Sprintf(`"message":%d`, messageID(id))) {
						t.Errorf("%s: %q, want the member's and the message's ID", msg, line)
					}
				}
				if strings.Contains(strings.ToLower(out), marker) {
					t.Errorf("the message's text, file or author in the log:\n%s", out)
				}
			})
		}
	}
}
