package extannounce

import (
	"errors"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Name is the module's name and settings group (ADR 0017 §2).
const Name = "extannounce"

// Setting keys that Validate names, and the route record's fields.
const (
	keyEnabled = "enabled"
	keyChannel = "channel"
	keyRoutes  = "routes"

	fieldURL     = "url"
	fieldChannel = "channel"
)

// Bounds of the settings (ADR 0017 §4).
const (
	maxRoutes = 10
	maxURL    = 500
)

// Settings are the extannounce group (ADR 0017 §4): posts on or off, the default channel, and
// per-repository routes.
type Settings struct {
	Enabled bool
	Channel snowflake.ID // posts of repositories without a route; 0 unset
	Routes  []Route
}

// Route sends one repository's posts to its own channel.
type Route struct {
	URL     string // compared with extindex.NormaliseURL; a URL no repository has is ignored
	Channel snowflake.ID
}

// DefaultSettings are the defaults: off, so a fresh install posts nothing.
func DefaultSettings() Settings { return Settings{} }

// textChannels are the channels posts can go to: text and announcement (ADR 0010 §2, §10).
func textChannels() []discord.ChannelType {
	return []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews}
}

// SettingsSpec describes the extannounce group.
func SettingsSpec() settings.Spec[Settings] {
	const posts, routes = "posts", "routes"
	record := []settings.Field[Route]{
		settings.String(fieldURL, func(r *Route) *string { return &r.URL }, settings.Opts{MaxLen: maxURL, NaturalKey: true}),
		settings.Channel(fieldChannel, func(r *Route) *snowflake.ID { return &r.Channel }, settings.Opts{ChannelTypes: textChannels()}),
	}
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Bool(keyEnabled, func(s *Settings) *bool { return &s.Enabled }, settings.Opts{Section: posts}),
			settings.Channel(keyChannel, func(s *Settings) *snowflake.ID { return &s.Channel }, settings.Opts{
				Section: posts, ChannelTypes: textChannels(),
			}),
			settings.Records(keyRoutes, func(s *Settings) *[]Route { return &s.Routes }, record, settings.Opts{
				Section: routes, MaxItems: maxRoutes,
			}),
		},
	}
}

// Validate reports what the module can't work with, by setting key; a route's problems are
// named by record field (routes.2.url). It can't see the extensions group, so a route for a URL
// that isn't a repository is health's to name.
func (s Settings) Validate() error {
	var errs []error
	if s.Enabled && s.Channel == 0 && len(s.Routes) == 0 {
		errs = append(errs, core.ErrRequiredWithout(keyChannel, keyRoutes))
	}
	first := make(map[string]int, len(s.Routes))
	for i := range s.Routes {
		r := &s.Routes[i]
		n := i + 1
		field := func(f string) string { return core.ItemField(keyRoutes, n, f) }
		if norm, ok := extindex.NormaliseURL(r.URL); !ok {
			errs = append(errs, core.ErrNotHTTPSURL(field(fieldURL)))
		} else if m, seen := first[norm]; seen {
			errs = append(errs, core.ErrSameKey(field(fieldURL), m))
		} else {
			first[norm] = n
		}
		if r.Channel == 0 {
			errs = append(errs, core.ErrUnset(field(fieldChannel)))
		}
	}
	return errors.Join(errs...)
}

// routes maps each route's normalised URL to its channel; an invalid URL is left out.
func (s *Settings) routes() map[string]snowflake.ID {
	out := make(map[string]snowflake.ID, len(s.Routes))
	for _, r := range s.Routes {
		if u, ok := extindex.NormaliseURL(r.URL); ok {
			out[u] = r.Channel
		}
	}
	return out
}

// channelFor is the channel a repository's posts go to: its route's, else the default; 0 none.
func (s *Settings) channelFor(routes map[string]snowflake.ID, url string) snowflake.ID {
	if ch, ok := routes[url]; ok {
		return ch
	}
	return s.Channel
}
