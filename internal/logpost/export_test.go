package logpost

import "github.com/disgoorg/snowflake/v2"

// Limits and overheads of the queue's byte budget.
const (
	MaxQueueBytes   = maxQueueBytes
	MaxFirstBytes   = maxFirstBytes
	PostOverhead    = postOverhead
	EmbedOverhead   = embedOverhead
	UnknownFileSize = unknownFileSize
)

// HumanBytes renders a size as the health row shows it.
func HumanBytes(n int) string { return humanBytes(n) }

// Size is a post's approximate size as the queue counts it.
func Size(p Post) int { return p.size() }

// EditSize is a queued edit's size as the queue counts it.
func EditSize(e Edit) int { return (&Post{edit: &e}).size() }

// QueuedBytes is what channelID's queue counts as held now.
func QueuedBytes(p *Poster, channelID snowflake.ID) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.chans[channelID]; c != nil {
		return c.bytes
	}
	return 0
}
