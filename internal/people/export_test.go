package people

import (
	"context"
	"iter"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// SetBudget replaces how a call's budget starts, so tests end it themselves.
func SetBudget(r *Resolver, f func(context.Context, time.Duration) (context.Context, context.CancelFunc)) {
	r.withTimeout = f
}

// SetJoined sets a function called once a call has joined the lookup of a user.
func SetJoined(r *Resolver, f func(snowflake.ID)) { r.joined = f }

// SetAnswered sets a function called once a call has taken a lookup's answer.
func SetAnswered(r *Resolver, f func(snowflake.ID)) { r.answered = f }

// SetFetched sets a function called once a lookup has ended.
func SetFetched(r *Resolver, f func(snowflake.ID)) { r.fetched = f }

// NormalASCII is the in-place normalisation of an ASCII name.
func NormalASCII(s string) string { return string(appendNormalASCII(nil, s)) }

// CacheLen is the number of lookup answers kept.
func CacheLen(r *Resolver) int { return r.cache.len() }

// Search is Members over a sequence of members.
func Search(guildID snowflake.ID, members iter.Seq[discord.Member], q string, limit int) []Person {
	return search(guildID, members, q, limit, newNorms())
}

// NormsLen is the number of normalised names kept.
func NormsLen(r *Resolver) int {
	r.norms.mu.Lock()
	defer r.norms.mu.Unlock()
	return len(r.norms.m)
}
