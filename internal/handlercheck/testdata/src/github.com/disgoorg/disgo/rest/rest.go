// Package rest stands in for disgo's: what the pass matches is the type RequestOpt.
package rest

type RequestConfig struct{}

type RequestOpt func(config *RequestConfig)

// Client is disgo's REST client, an interface over methods ending in ...RequestOpt.
type Client interface {
	CreateMessage(channelID uint64, opts ...RequestOpt) error
}

// Members is one of disgo's REST groups.
type Members interface {
	GetMember(guildID, userID uint64, opts ...RequestOpt) error
}

// ClientImpl is a concrete REST type.
type ClientImpl struct{}

func (*ClientImpl) AddBan(guildID, userID uint64, opts ...RequestOpt) error { return nil }
