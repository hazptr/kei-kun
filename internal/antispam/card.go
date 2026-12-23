package antispam

import (
	"bytes"
	"crypto/sha256"
	_ "embed" // the honeypot picture
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/disgo/discord"
)

// The honeypot notice's card (ADR 0021, amended 2026-12-22), pure: Discord's component layout
// with the heading and text beside the picture, and the ban counter as a button that can't be
// pressed.

// The bounds of the card's settings.
const (
	// noticeMaxHeading and noticeMaxLen bound the heading and the text; Discord allows a card
	// 4000 characters of text.
	noticeMaxHeading = 200
	noticeMaxLen     = 2000
	// noticeMaxURL bounds the picture's link: Discord's limit.
	noticeMaxURL = 2048
	// maxCountStart bounds the counter's starting count.
	maxCountStart = 1_000_000_000
)

const (
	// cardID is the card's container ID, which Discord gives back: a scan knows the card by it.
	cardID = 21_001
	// cardCounterID is the counter's custom ID. Discord requires one; a disabled button sends no
	// interaction.
	cardCounterID = "antispam:honeypot:bans"
	// cardPicture is the picture's file name on the message.
	cardPicture = "honeypot.png"
)

// honeypotPNG is the bot's own picture, drawn in honeypot.svg and rendered at 320 px, four times
// the size Discord shows.
//
//go:embed honeypot.png
var honeypotPNG []byte

// card is what the notice's message shows.
type card struct {
	Heading, Text string
	Image         string // the picture's link; "" is honeypotPNG
	Alt           string // the picture's alternative text
	Color         int    // the accent color; 0 is none
	Counter       string // the counter's label; "" hides it
}

// components are the card's.
func (c card) components() []discord.LayoutComponent {
	picture := c.Image
	if picture == "" {
		picture = "attachment://" + cardPicture
	}
	parts := []discord.ContainerSubComponent{discord.SectionComponent{
		Components: []discord.SectionSubComponent{
			discord.TextDisplayComponent{Content: "## " + c.Heading},
			discord.TextDisplayComponent{Content: c.Text},
		},
		Accessory: discord.ThumbnailComponent{Media: discord.UnfurledMediaItem{URL: picture}, Description: c.Alt},
	}}
	if c.Counter != "" {
		parts = append(parts, discord.ActionRowComponent{Components: []discord.ActionRowSubComponent{discord.ButtonComponent{
			Style: discord.ButtonStyleSecondary, Label: c.Counter, Emoji: &discord.ComponentEmoji{Name: "🍯"},
			CustomID: cardCounterID, Disabled: true,
		}}})
	}
	return []discord.LayoutComponent{discord.ContainerComponent{ID: cardID, AccentColor: c.Color, Components: parts}}
}

// files is the picture to upload: none when it is a link. The description makes disgo list the
// file in the message's attachments, which an edit needs to drop the earlier upload.
func (c card) files() []*discord.File {
	if c.Image != "" {
		return nil
	}
	return []*discord.File{discord.NewFile(cardPicture, c.Alt, bytes.NewReader(honeypotPNG))}
}

// create is the card's post. It pings nobody.
func (c card) create() discord.MessageCreate {
	return discord.MessageCreate{
		Flags: discord.MessageFlagIsComponentsV2, Components: c.components(), Files: c.files(),
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// update is the edit that makes a posted card show c: every component, and the picture uploaded
// again in place of the earlier one (or none, for a link). A plain message turns into a card only
// when its content is emptied in the same edit. It pings nobody.
func (c card) update(plain bool) discord.MessageUpdate {
	flags, components := discord.MessageFlagIsComponentsV2, c.components()
	u := discord.MessageUpdate{
		Flags: &flags, Components: &components, Files: c.files(), Attachments: &[]discord.AttachmentUpdate{},
		AllowedMentions: &discord.AllowedMentions{},
	}
	if plain {
		u.Content = new(string)
	}
	return u
}

// sum identifies what c shows, the layout and the picture's bytes included: two cards with the
// same sum look the same.
func (c card) sum() (string, error) {
	raw, err := json.Marshal(c.components())
	if err != nil {
		return "", fmt.Errorf("encode honeypot card: %w", err)
	}
	h := sha256.New()
	_, _ = h.Write(raw) // a hash's Write never fails
	if c.Image == "" {
		_, _ = h.Write(honeypotPNG)
	}
	return hex.EncodeToString(h.Sum(nil)[:16]), nil
}

// isCard reports whether m, a message of the bot's, is a honeypot card: the component layout with
// the card's container.
func isCard(m *discord.Message) bool {
	return m.Flags.Has(discord.MessageFlagIsComponentsV2) &&
		slices.ContainsFunc(m.Components, func(c discord.LayoutComponent) bool {
			box, ok := c.(discord.ContainerComponent)
			return ok && box.ID == cardID
		})
}

// imageURL reports whether s is a picture's link Discord accepts: absolute https, with a dot inside
// its host and no user info or fragment. Whether a picture is there is not checked: Discord shows a
// dead link as none.
func imageURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && strings.Contains(strings.Trim(u.Hostname(), "."), ".") &&
		u.User == nil && u.Fragment == ""
}

// parseColor reads "#rrggbb" as an accent color; "" is 0, none. Black, Discord's 0, would read as
// none, so it is the next color to it.
func parseColor(s string) (color int, ok bool) {
	if s == "" {
		return 0, true
	}
	if !regexp.MustCompile(`^#[0-9a-fA-F]{6}$`).MatchString(s) {
		return 0, false
	}
	n, err := strconv.ParseInt(s[1:], 16, 32)
	return max(int(n), 1), err == nil
}
