package reports

import (
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// The bounds of a post, in UTF-16 units: together they keep its two embeds under Discord's 6,000, the
// first one's text under 4,096.
const (
	maxDescription = 4096
	maxText        = 2800 // the message's text, escaped and quoted
	maxFilesText   = 1000 // the list of its files
	maxFiles       = 5    // files listed with their links
	maxFileName    = 40
	maxFileURL     = 700
	maxName        = 48 // a member's name, escaped
	maxReason      = 200
	maxReasonText  = 220 // the reason, escaped
	maxReporters   = 5   // reporters listed
)

// subject is who is reported, and the message if it is one.
type subject struct {
	user snowflake.ID
	name string
	// bot is an app or a webhook, which reads no reports.
	bot bool
	// webhook has no account to show.
	webhook bool
	message *message // nil: the member themself
}

// message is the copy of a reported message.
type message struct {
	id, channel snowflake.ID
	text        string // its own and what it forwards
	files       []file
	embeds      int
	stickers    int
	polls       int
}

// file is an attachment.
type file struct{ name, url string }

// subjectOf copies msg.
func subjectOf(msg *discord.Message) subject {
	c := &message{id: msg.ID, channel: msg.ChannelID, embeds: len(msg.Embeds), stickers: len(msg.StickerItems)}
	if msg.Poll != nil {
		c.polls = 1
	}
	texts := append([]string{msg.Content}, displays(msg.AllComponents())...)
	atts := slices.Clone(msg.Attachments)
	for i := range msg.MessageSnapshots {
		f := &msg.MessageSnapshots[i].Message
		texts = append(append(texts, f.Content), displays(f.AllComponents())...)
		atts = append(atts, f.Attachments...)
		c.embeds += len(f.Embeds)
		c.stickers += len(f.StickerItems)
	}
	texts = slices.DeleteFunc(texts, func(s string) bool { return strings.TrimSpace(s) == "" })
	c.text = strings.Join(texts, "\n")
	for i := range atts {
		c.files = append(c.files, file{name: atts[i].Filename, url: atts[i].URL})
	}
	return subject{
		user: msg.Author.ID, name: msg.Author.Username, bot: msg.Author.Bot || msg.WebhookID != nil,
		webhook: msg.WebhookID != nil && !isApp(msg), message: c,
	}
}

// displays are the texts of a message an app built from components, which has no content.
func displays(components iter.Seq[discord.Component]) []string {
	var out []string
	for c := range components {
		if t, ok := c.(discord.TextDisplayComponent); ok {
			out = append(out, t.Content)
		}
	}
	return out
}

// isApp reports whether msg is an app's answer to a command, which carries a webhook's ID too.
func isApp(msg *discord.Message) bool { return msg.InteractionMetadata != nil }

// link is the reported message's address, by which its post is found again.
func (s *subject) link(guild snowflake.ID) string {
	return discord.MessageURL(guild, s.message.channel, s.message.id)
}

// reporter is one report.
type reporter struct {
	id     snowflake.ID
	name   string
	reason string // "" for none
	at     time.Time
}

// line is the reporter's line in a post: their mention first, which reportersOf reads back.
func (r *reporter) line(p *i18n.Printer) string {
	name, at := inline(r.name, maxName), discordfmt.Relative(r.at)
	text := msgReporter(name, at)
	if reason := inline(r.reason, maxReasonText); reason != "" {
		text = msgReporterReason(name, at, reason)
	}
	return mention(r.id) + " " + p.Text(text)
}

// inline is text from a member within a line, in at most room units.
func inline(s string, room int) string {
	return discordfmt.Cut(discordfmt.Defuse(discordfmt.Plain(s)), room, discordfmt.EscapeInline)
}

func mention(id snowflake.ID) string { return fmt.Sprintf("<@%d>", id) }

// The custom ID of the Done button, whole and under the module.
const (
	donePattern = "/done"
	doneID      = "/" + Name + donePattern
)

// newPost is the post of a first report: what is reported, who reported it, and the buttons.
// dashboard is its https origin; "": no link to the member's page.
func newPost(p *i18n.Printer, guild snowflake.ID, dashboard string, about *subject, by *reporter) discord.MessageCreate {
	var row []discord.ActionRowSubComponent
	if about.message != nil {
		row = append(row, discord.NewLinkButton(p.Text(msgButtonMessage()), about.link(guild)))
	}
	if dashboard != "" && !about.webhook {
		row = append(row, discord.NewLinkButton(p.Text(msgButtonMember()), dashboard+"/members/"+about.user.String()))
	}
	row = append(row, discord.NewSuccessButton(p.Text(msgButtonDone()), doneID))
	return discord.MessageCreate{
		Embeds: []discord.Embed{
			{Title: p.Text(msgTitle()), Description: describe(p, about), Color: discordfmt.ColorOrange},
			{Title: p.Text(msgReports(1)), Description: by.line(p), Color: discordfmt.ColorOrange},
		},
		Components:      []discord.LayoutComponent{discord.NewActionRow(row...)},
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// describe is what is reported: who, and the message with where, when, its text and what else it has.
func describe(p *i18n.Printer, about *subject) string {
	who := fmt.Sprintf("%s (`%d`)", inline(about.name, maxName), about.user)
	if !about.webhook {
		who = mention(about.user) + " " + who
	}
	m := about.message
	if m == nil {
		return who
	}
	head := p.Text(msgSentIn(who, fmt.Sprintf("<#%d>", m.channel), discordfmt.Relative(m.id.Time())))
	var tail []string
	if len(m.files) > 0 {
		tail = append(tail, p.Text(filesLine(m.files)))
	}
	if rest := others(m); rest.ID != "" {
		tail = append(tail, p.Text(rest))
	}
	lines := []string{head}
	switch text := cleanText(m.text); {
	case text != "":
		room := maxDescription - discordfmt.Units(head) - len("\n> ") - discordfmt.Units("\n"+strings.Join(tail, "\n"))
		lines = append(lines, "> "+discordfmt.Cut(discordfmt.Defuse(text), min(room, maxText), quoted))
	case len(tail) == 0:
		tail = append(tail, p.Text(msgNoText()))
	}
	return strings.Join(append(lines, tail...), "\n")
}

// quoted escapes s and quotes every line after the first, so no line of a member's reads as one of the
// post's own.
func quoted(s string) string { return strings.ReplaceAll(discordfmt.Escape(s), "\n", "\n> ") }

// cleanText is text of several lines without invisible characters, every kind of line break a "\n".
func cleanText(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\r\n", "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\n', r == '\r', r == '\v', r == '\f', r == '\u0085', r == '\u2028', r == '\u2029':
			return '\n'
		case unicode.IsSpace(r):
			return ' '
		case discordfmt.Invisible(r):
			return -1
		default:
			return r
		}
	}, s))
}

// filesLine lists the first files by name with their links, and how many more there are.
func filesLine(files []file) core.Msg {
	const sep = ", "
	var shown []string
	room := maxFilesText
	for _, f := range files[:min(len(files), maxFiles)] {
		s := f.String()
		if room -= discordfmt.Units(s + sep); room < 0 {
			break
		}
		shown = append(shown, s)
	}
	list := strings.Join(shown, sep)
	if more := len(files) - len(shown); more > 0 {
		return msgFilesMore(list, more)
	}
	return msgFiles(list)
}

// String is the file's name, linked unless its address could break out of the link.
func (f file) String() string {
	name := inline(f.name, maxFileName)
	if !strings.HasPrefix(f.url, "https://") || len(f.url) > maxFileURL || strings.ContainsAny(f.url, "()<>[]\\ \t\r\n") {
		return name
	}
	return "[" + name + "](" + f.url + ")"
}

// others counts what a message has besides text and files; the zero Msg for nothing.
func others(m *message) core.Msg {
	var out core.Msg
	for _, c := range []struct {
		n   int
		msg func(int) core.Msg
	}{{m.embeds, msgEmbeds}, {m.stickers, msgStickers}, {m.polls, msgPolls}} {
		switch {
		case c.n == 0:
		case out.ID == "":
			out = c.msg(c.n)
		default:
			out = msgList(out, c.msg(c.n))
		}
	}
	return out
}

// contents are the text and the files a post's description shows. Its first line, who and where, is left
// out, for names change; so is what else the message has, for Discord adds a link's preview later.
func contents(description string) (text, files string) {
	var quote []string
	for _, line := range strings.Split(description, "\n")[1:] {
		switch {
		case strings.HasPrefix(line, ">"):
			quote = append(quote, line)
		case strings.Contains(line, "](https://"):
			files = signature.ReplaceAllString(line, ")")
		}
	}
	return strings.Join(quote, "\n"), files
}

// signature is the end of a file's address, which Discord makes anew every time.
var signature = regexp.MustCompile(`\?[^)]*\)`)

// findPost is the newest of msgs, newest first, that is self's post of about's message with the text and
// files it has now. A message changed since has none: staff saw another one.
func findPost(p *i18n.Printer, msgs []discord.Message, self, guild snowflake.ID, about *subject) (*discord.Message, bool) {
	link := about.link(guild)
	text, files := contents(describe(p, about))
	for i := range msgs {
		if msgs[i].Author.ID != self || !isPost(&msgs[i]) {
			continue
		}
		if t, f := contents(msgs[i].Embeds[0].Description); t != text || f != files {
			continue
		}
		for c := range msgs[i].AllComponents() {
			if b, ok := c.(discord.ButtonComponent); ok && b.URL == link {
				return &msgs[i], true
			}
		}
	}
	return nil, false
}

// isPost reports whether post has a post's embeds: what is reported, and the reports.
func isPost(post *discord.Message) bool { return len(post.Embeds) == 2 }

// isOpen reports whether post still has its Done button.
func isOpen(post *discord.Message) bool {
	for c := range post.AllComponents() {
		if b, ok := c.(discord.ButtonComponent); ok && b.CustomID == doneID {
			return true
		}
	}
	return false
}

// reporterLine is the start of a reporter's line. A reason holds no line break, so it starts none.
var reporterLine = regexp.MustCompile(`(?m)^<@(\d{1,20})> `)

// reportersOf are the members listed in post.
func reportersOf(post *discord.Message) []string {
	lines := reporterLine.FindAllStringSubmatch(post.Embeds[1].Description, -1)
	ids := make([]string, 0, len(lines))
	for _, m := range lines {
		ids = append(ids, m[1])
	}
	return ids
}

// withReport is post's change for one more report; false when the post stays as it is: it lists the
// most it can, and says already that there are more.
func withReport(p *i18n.Printer, post *discord.Message, by *reporter) (discord.MessageUpdate, bool) {
	embeds := slices.Clone(post.Embeds)
	n := len(reportersOf(post))
	if n >= maxReporters {
		title := p.Text(msgReportsOver(maxReporters))
		if embeds[1].Title == title {
			return discord.MessageUpdate{}, false
		}
		embeds[1].Title = title
	} else {
		embeds[1].Title = p.Text(msgReports(n + 1))
		embeds[1].Description += "\n" + by.line(p)
	}
	return discord.MessageUpdate{Embeds: &embeds, AllowedMentions: &discord.AllowedMentions{}}, true
}

// asDone is post's change for by having handled it: grey, with their name, without the button. A post
// whose embeds staff removed gets the name as its content.
func asDone(p *i18n.Printer, post *discord.Message, by discord.User, now time.Time) discord.MessageUpdate {
	mu := discord.MessageUpdate{AllowedMentions: &discord.AllowedMentions{}}
	line := p.Text(msgDoneBy(mention(by.ID)+" "+inline(by.Username, maxName), discordfmt.Relative(now)))
	if isPost(post) {
		embeds := slices.Clone(post.Embeds)
		for i := range embeds {
			embeds[i].Color = discordfmt.ColorGrey
		}
		embeds[1].Description += "\n\n" + line
		mu.Embeds = &embeds
	} else {
		mu.Content = &line
	}
	var links []discord.ActionRowSubComponent
	for c := range post.AllComponents() {
		if b, ok := c.(discord.ButtonComponent); ok && b.URL != "" {
			links = append(links, b)
		}
	}
	rows := []discord.LayoutComponent{}
	if len(links) > 0 {
		rows = append(rows, discord.NewActionRow(links...))
	}
	mu.Components = &rows
	return mu
}
