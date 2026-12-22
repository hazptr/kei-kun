package autoresp

import (
	"log/slog"
	"runtime"
	"testing"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/reply"
)

// BenchmarkStep is the step on a message no rule matches, the most rules set: what every
// member's message costs (docs/autoresp.md).
func BenchmarkStep(b *testing.B) {
	c := discordtest.Client(&discordtest.Rest{})
	seedCaches(b, c)
	set := benchRules(b)
	for name, text := range benchMessages() {
		b.Run(name, func(b *testing.B) {
			m := &Module{caches: c.Caches, cool: reply.NewCooldowns[coolKey](maxCooldowns), log: slog.New(slog.DiscardHandler)}
			m.rules.Store(set)
			msg := &core.Message{Event: discordtest.GuildMessage(c, discord.Message{
				ChannelID: chanA, Content: text, Author: discord.User{ID: memberID}, Member: &discord.Member{},
			})}
			b.ReportAllocs()
			for b.Loop() {
				if v, err := m.OnMessage(b.Context(), msg); v != core.Pass || err != nil {
					b.Fatal(v, err)
				}
			}
		})
	}
}

// BenchmarkBuild compiles 200 rules, what a reload costs, and reports the bytes they hold.
func BenchmarkBuild(b *testing.B) {
	var set *ruleset
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	set = benchRules(b)
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(set)
	held := float64(after.HeapAlloc) - float64(before.HeapAlloc)
	for b.Loop() {
		benchRules(b)
	}
	b.ReportMetric(held, "held-B")
}
