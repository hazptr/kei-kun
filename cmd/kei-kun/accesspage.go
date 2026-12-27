package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/access/accessapi"
	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
)

// ownPages are the settings section and the Access page.
func ownPages(guild snowflake.ID, set botSettings, pick *i18n.Locales, acc *access.Service, fb *featureBuild,
	client *bot.Client, ppl *people.Resolver, posts *logpost.Poster, sync *cmdsync.Module,
	description func(context.Context) (string, error), log *slog.Logger,
) (*settingsapi.API, *accessapi.API, error) {
	sapi, err := settingsSection(guild, set, pick, client.Caches, acc, ppl, fb.running, description)
	if err != nil {
		return nil, nil, err
	}
	page, err := accessPage(guild, set, acc, client, ppl, posts, pick, sync.PickerCaps, log)
	if err != nil {
		return nil, nil, err
	}
	return sapi, page, nil
}

// accessPage builds the dashboard's Access page API over the registered access group: the
// member check reads the member over REST as the dashboard's access check does, declarers are
// named by their module's label on its page (else their settings group's title), a settings
// capability stands with its group's module, and
// the picker note comes from the commands' registration.
func accessPage(guild snowflake.ID, set botSettings, acc *access.Service, client *bot.Client, ppl *people.Resolver,
	posts *logpost.Poster, pick *i18n.Locales, picker func() map[core.CapID][]discord.Permissions, log *slog.Logger,
) (*accessapi.API, error) {
	var g *settings.Group
	titles, homes := map[string]core.Msg{}, map[core.CapID]string{}
	for _, sg := range set.groups {
		if sg.Name() == access.Name {
			g = sg
		}
		titles[sg.Module()] = sg.Title()
		homes[settingsapi.CapGroup(sg.Name())] = sg.Module()
	}
	if g == nil {
		return nil, errors.New("access page: no access settings group")
	}
	if set.modulesGroup != nil {
		fields := set.modulesGroup.Fields()
		for i := range fields {
			titles[fields[i].Key] = fields[i].Label
		}
	}
	api, err := accessapi.New(accessapi.Deps{
		Service: acc, Group: g, GuildID: guild, Roles: client.Caches,
		Members: memberCheck{dashboard.NewAccess(client.Rest, guild)},
		People:  ppl, Posts: posts, Shared: set.shared.src, Locales: pick,
		Titles: func(name string) (core.Msg, bool) {
			m, ok := titles[name]
			return m, ok
		},
		Home: func(c core.CapID) (string, bool) {
			name, ok := homes[c]
			return name, ok
		},
		Picker: picker, Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("access page: %w", err)
	}
	return api, nil
}

// memberCheck is the Access page's MemberReader on the dashboard's access check.
type memberCheck struct{ a dashboard.Access }

// Member implements accessapi.MemberReader.
func (m memberCheck) Member(ctx context.Context, user snowflake.ID) (core.Member, error) {
	st, err := m.a.Check(ctx, user)
	switch {
	case errors.Is(err, dashboard.ErrRefused):
		return core.Member{}, fmt.Errorf("%w: %w", accessapi.ErrNotMember, err)
	case err != nil:
		return core.Member{}, fmt.Errorf("check member: %w", err)
	}
	return st.Member(user), nil
}
