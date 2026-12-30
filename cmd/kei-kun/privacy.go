package main

import (
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/autoresp"
	"github.com/hazptr/kei-kun/internal/botmsg"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/privacy"
	"github.com/hazptr/kei-kun/internal/quotes"
	"github.com/hazptr/kei-kun/internal/reports"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/starboard"
	"github.com/hazptr/kei-kun/internal/sticky"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/updates"
	"github.com/hazptr/kei-kun/internal/welcome"
)

// newPrivacy is the privacy page (ADR 0036) over what fb built.
func newPrivacy(cfg Config, set botSettings, fb *featureBuild, pool *pgxpool.Pool) *privacy.Service {
	return privacy.New(privacy.Deps{
		Shared: orEmpty(set.shared.src), Parts: privacyParts(cfg, set, fb), DB: pool, Now: time.Now,
	})
}

// privacyParts are the parts of the bot that hold members' data, in the page's order. A package whose
// tables hold any is listed here, whatever its mode (TestPrivacyCoversSchema).
func privacyParts(cfg Config, set botSettings, fb *featureBuild) []privacy.Part {
	shadow := false
	for name, mode := range fb.running {
		shadow = shadow || mode == core.ModeShadow && fb.built[name]
	}
	part := func(running bool, declare func() core.Privacy) privacy.Part {
		return privacy.Part{Running: running, Declare: declare}
	}
	// What Levels, filing and the starboard show and send away they do only On.
	onlyOn := func(name string, declare func() core.Privacy) func() core.Privacy {
		return func() core.Privacy {
			p := declare()
			if fb.running[name] != core.ModeOn {
				p.Seen = nil
			}
			return p
		}
	}
	// Text in files is read for these two only, logs for the rules alone.
	logs := fb.built[autoresp.Name]
	images := cfg.OCRSocket != "" && (logs || fb.built["github"])
	return []privacy.Part{
		part(fb.built[modlog.Name], declared(set.modlog.src, modlog.DefaultSettings, modlog.Privacy)),
		part(fb.built["antispam"], declared(set.antispam.src, antispam.DefaultSettings, antispam.Privacy)),
		part(fb.built["mod"] || fb.built["antispam"], cases.Privacy), // both open cases
		part(fb.built["mod"], mod.Privacy),
		part(fb.built["levels"], onlyOn("levels", levels.Privacy)),
		part(fb.built["github"], declared(set.github.src, github.DefaultSettings, func(s github.Settings) core.Privacy {
			return github.Privacy(s, cfg.GitHubToken != "")
		})),
		part(fb.built["github"], onlyOn("github", declared(set.filing.src, filing.DefaultSettings, filing.Privacy))),
		part(fb.built[autoresp.Name], autoresp.Privacy),
		part(fb.built["tags"], tags.Privacy),
		part(fb.built[sticky.Name], sticky.Privacy),
		part(fb.built[botmsg.Name], botmsg.Privacy),
		part(fb.built[updates.Name], updates.Privacy),
		part(fb.built[welcome.Name], welcome.Privacy),
		part(images || logs, func() core.Privacy { return imagetext.Privacy(images, logs) }),
		part(fb.built[emoji.Name], declared(set.emoji.src, emoji.DefaultSettings, emoji.Privacy)),
		part(fb.built[reports.Name], reports.Privacy),
		part(fb.built[quotes.Name], quotes.Privacy),
		part(fb.built[starboard.Name], onlyOn(starboard.Name, starboard.Privacy)),
		part(true, func() core.Privacy { return shadowlog.Privacy(shadow) }),
		part(true, dashboard.Privacy),
		part(true, settings.Privacy),
	}
}

// declared declares with src's settings in force, or the defaults while the stored group is invalid
// (src nil) and the feature is down.
func declared[T core.Settings](src core.Source[T], defaults func() T, declare func(T) core.Privacy) func() core.Privacy {
	if src == nil {
		src = core.Fixed(defaults())
	}
	return func() core.Privacy { return declare(src.Current()) }
}
