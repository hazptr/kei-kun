// Package discordtest gives tests of Discord-facing code a recording REST fake, a real
// bot.Client around it with seeded caches, and builders for gateway events and interactions.
// Only tests import it.
package discordtest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// REST methods the fake implements, as recorded in Call.Method.
const (
	MethodCreateMessage = "CreateMessage"
	MethodUpdateMessage = "UpdateMessage"
	MethodDeleteMessage = "DeleteMessage"
	// MethodCrosspostMessage publishes a message of an announcement channel.
	MethodCrosspostMessage = "CrosspostMessage"
	// MethodBulkDeleteMessages deletes 2 to 100 messages of one channel.
	MethodBulkDeleteMessages = "BulkDeleteMessages"
	MethodAddBan             = "AddBan"
	MethodDeleteBan          = "DeleteBan"
	MethodUpdateMember       = "UpdateMember"
	MethodRemoveMember       = "RemoveMember"
	MethodAddMemberRole      = "AddMemberRole"
	MethodRemoveMemberRole   = "RemoveMemberRole"
	MethodGetBan             = "GetBan"
	MethodGetMember          = "GetMember"
	MethodGetUser            = "GetUser"
	MethodGetGuild           = "GetGuild"
	// MethodGetMessage reads one message; MethodGetMessages a channel's newest.
	MethodGetMessage  = "GetMessage"
	MethodGetMessages = "GetMessages"
	// MethodGetReactions reads a page of those who reacted to a message with an emoji.
	MethodGetReactions = "GetReactions"
	// MethodGetChannelPins reads a page of a channel's pins.
	MethodGetChannelPins = "GetChannelPins"
	// MethodGetAuditLog reads a page of the audit log.
	MethodGetAuditLog = "GetAuditLog"
	// MethodUpdateChannel changes a channel or thread.
	MethodUpdateChannel = "UpdateChannel"

	MethodGetChannel                = "GetChannel"
	MethodUpdatePermissionOverwrite = "UpdatePermissionOverwrite"
	MethodDeletePermissionOverwrite = "DeletePermissionOverwrite"
	// MethodSetGuildCommands replaces an application's commands in a guild.
	MethodSetGuildCommands = "SetGuildCommands"
	// MethodCreateDMChannel opens a DM channel with a user.
	MethodCreateDMChannel = "CreateDMChannel"
	// MethodUpdateInteractionResponse edits an interaction's original response.
	MethodUpdateInteractionResponse = "UpdateInteractionResponse"
	// MethodGetInteractionResponse reads an interaction's original response.
	MethodGetInteractionResponse = "GetInteractionResponse"
	// MethodDeleteInteractionResponse deletes an interaction's original response.
	MethodDeleteInteractionResponse = "DeleteInteractionResponse"
	// MethodCreateFollowupMessage sends an interaction follow-up.
	MethodCreateFollowupMessage = "CreateFollowupMessage"
	// MethodLeaveGuild removes the bot from a guild.
	MethodLeaveGuild = "LeaveGuild"

	MethodGetEmojis   = "GetEmojis"
	MethodCreateEmoji = "CreateEmoji"
	MethodUpdateEmoji = "UpdateEmoji"
	MethodDeleteEmoji = "DeleteEmoji"

	MethodGetApplicationEmojis   = "GetApplicationEmojis"
	MethodCreateApplicationEmoji = "CreateApplicationEmoji"
	MethodDeleteApplicationEmoji = "DeleteApplicationEmoji"
	MethodExpirePoll             = "ExpirePoll"
)

// Call is one recorded REST call. Only the fields the method takes are set.
type Call struct {
	Method    string
	GuildID   snowflake.ID
	ChannelID snowflake.ID
	MessageID snowflake.ID
	// UserID is the user, or the role or member a permission overwrite is for.
	UserID     snowflake.ID
	DeleteSpan time.Duration
	// Reason is the decoded audit log reason (rest.WithReason); "" if none.
	Reason string
	// HasDeadline reports whether the call carried a context with a deadline (rest.WithCtx).
	HasDeadline bool
	// CtxDone reports whether the call's context (rest.WithCtx) had already ended.
	CtxDone bool
	// Message is set for CreateMessage and CreateFollowupMessage; its files, and UpdateMessage's, are read into Files.
	Message *discord.MessageCreate
	Files   []File
	// Member is set for UpdateMember.
	Member *discord.MemberUpdate
}

// EmojiWrite is a recorded UpdateEmoji or DeleteEmoji call: its method, the emoji and an edit's
// update.
type EmojiWrite struct {
	Method string
	ID     snowflake.ID
	Update *discord.EmojiUpdate
}

// MessageEdit is a recorded UpdateMessage call and the update it sent.
type MessageEdit struct {
	Call
	Update discord.MessageUpdate
}

// File is an uploaded file as the REST call read it.
type File struct {
	Name    string
	Content string
}

// Rest is a recording fake of rest.Rest. It embeds a nil rest.Rest, so a method it doesn't
// implement panics: a test that reaches one shows the fake needs it. The zero value is ready to
// use and safe for concurrent use.
type Rest struct {
	rest.Rest

	mu      sync.Mutex
	calls   []Call
	bulks   []BulkDeleteCall
	chans   []discord.ChannelUpdate // UpdateChannel's, in order
	held    map[snowflake.ID]*heldChannel
	edits   []discord.MessageUpdate
	updates []MessageEdit
	roles   []RoleChange
	fails   []failure
	blocks  map[string]chan struct{}
	nextID  snowflake.ID
	answers map[string]snowflake.ID // the original responses read, by interaction token
	nonces  map[string]snowflake.ID // the message each enforced nonce made
	members map[snowflake.ID]discord.Member
	users   map[snowflake.ID]discord.User
	bans    map[snowflake.ID]string // the reasons, by user
	guilds  map[snowflake.ID]discord.RestGuild
	cmds    map[snowflake.ID][]discord.ApplicationCommandCreate
	msgs    map[snowflake.ID]discord.Message
	pins    map[snowflake.ID]time.Time // when, by message
	reacted map[reactionKey][]discord.User
	emojis  map[snowflake.ID][]discord.Emoji
	creates []discord.EmojiCreate
	writes  []EmojiWrite
	creator snowflake.ID
	audit   []discord.AuditLogEntry
	forbid  *window
}

// ErrUnknownMessage is what GetMessage returns for a message the fake doesn't hold: the 404
// Discord answers, as disgo returns it.
var ErrUnknownMessage = notFound(rest.JSONErrorCodeUnknownMessage, "Unknown Message")

// ErrUnknownChannel is the 404 Discord answers for a channel that doesn't exist, as disgo
// returns it; tests fail a call with it.
var ErrUnknownChannel = notFound(rest.JSONErrorCodeUnknownChannel, "Unknown Channel")

// SetMessage makes the fake hold m (in its ChannelID): GetMessage and GetMessages find it,
// UpdateMessage changes it, DeleteMessage and BulkDeleteMessages remove it. CreateMessage holds
// what it creates the same way, authored by SelfID.
func (r *Rest) SetMessage(m discord.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setMessageLocked(m)
}

func (r *Rest) setMessageLocked(m discord.Message) {
	if r.msgs == nil {
		r.msgs = make(map[snowflake.ID]discord.Message)
	}
	r.msgs[m.ID] = m
}

// Pin pins the message id, one the fake holds, as someone would at at.
func (r *Rest) Pin(id snowflake.ID, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pins == nil {
		r.pins = map[snowflake.ID]time.Time{}
	}
	r.pins[id] = at
	m := r.msgs[id]
	m.Pinned = true
	r.msgs[id] = m
}

// RemoveMessage makes the fake forget the message id, as a delete nobody recorded would (one by
// hand in the client).
func (r *Rest) RemoveMessage(id snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.msgs, id)
}

// Message returns the message the fake holds with id.
func (r *Rest) Message(id snowflake.ID) (discord.Message, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.msgs[id]
	return m, ok
}

// SetBanned makes GetBan find a ban of userID, one without a reason.
func (r *Rest) SetBanned(userID snowflake.ID) { r.SetBan(userID, "") }

// SetBan bans userID with reason, whatever ban there is.
func (r *Rest) SetBan(userID snowflake.ID, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setBan(userID, reason)
}

func (r *Rest) setBan(userID snowflake.ID, reason string) {
	if r.bans == nil {
		r.bans = make(map[snowflake.ID]string)
	}
	r.bans[userID] = reason
}

// Unban lifts userID's ban, if any.
func (r *Rest) Unban(userID snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.bans, userID)
}

// Banned is the reason of userID's ban; false without one.
func (r *Rest) Banned(userID snowflake.ID) (reason string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reason, ok = r.bans[userID]
	return reason, ok
}

// ErrUnknownBan is what GetBan and DeleteBan return for a user who isn't banned: the 404 Discord
// answers, as disgo returns it.
var ErrUnknownBan = notFound(rest.JSONErrorCodeUnknownBan, "Unknown Ban")

// ErrUnknownMember is what GetMember returns for a user SetMember didn't set: the 404 Discord
// answers, as disgo returns it.
var ErrUnknownMember = notFound(rest.JSONErrorCodeUnknownMember, "Unknown Member")

// ErrUnknownGuild is what GetGuild returns for a guild SetGuild didn't set, and GetMember once
// any guild is set (the bot isn't in that one).
var ErrUnknownGuild = notFound(rest.JSONErrorCodeUnknownGuild, "Unknown Guild")

func notFound(code rest.JSONErrorCode, msg string) error {
	return &rest.Error{
		Response: &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found"},
		Code:     code, Message: msg,
	}
}

// SetGuild makes GetGuild return g (its roles with their permissions, and its owner).
func (r *Rest) SetGuild(g discord.RestGuild) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.guilds == nil {
		r.guilds = make(map[snowflake.ID]discord.RestGuild)
	}
	r.guilds[g.ID] = g
}

// SetMember makes GetMember return m for its user.
func (r *Rest) SetMember(m discord.Member) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.members == nil {
		r.members = make(map[snowflake.ID]discord.Member)
	}
	r.members[m.User.ID] = m
}

// ErrUnknownUser is what GetUser returns for a user SetUser didn't set.
var ErrUnknownUser = errors.New("404 Not Found: Unknown User")

// SetUser makes GetUser return u.
func (r *Rest) SetUser(u discord.User) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.users == nil {
		r.users = make(map[snowflake.ID]discord.User)
	}
	r.users[u.ID] = u
}

type failure struct {
	method string
	match  func(Call) bool
	err    error
}

// Fail makes every later call of method fail with err.
func (r *Rest) Fail(method string, err error) {
	r.FailWhere(method, err, nil)
}

// FailWhere makes later calls of method that match accepts fail with err; a nil match accepts
// all. The first matching rule wins.
func (r *Rest) FailWhere(method string, err error, match func(Call) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fails = append(r.fails, failure{method: method, match: match, err: err})
}

// Block makes later calls of method wait until their context (rest.WithCtx) ends and then
// fail with its error, like a request stuck on Discord's rate limit. Each call sends on the
// returned channel (buffered for 16) when it starts waiting.
func (r *Rest) Block(method string) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.blocks == nil {
		r.blocks = make(map[string]chan struct{})
	}
	ch := make(chan struct{}, 16)
	r.blocks[method] = ch
	return ch
}

// Calls returns the recorded calls in order, failed ones included.
func (r *Rest) Calls() []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Call, len(r.calls))
	copy(out, r.calls)
	return out
}

// Methods returns the method names of the recorded calls in order.
func (r *Rest) Methods() []string {
	calls := r.Calls()
	out := make([]string, len(calls))
	for i := range calls {
		out[i] = calls[i].Method
	}
	return out
}

// Edits returns the successful UpdateInteractionResponse edits in order.
func (r *Rest) Edits() []discord.MessageUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]discord.MessageUpdate(nil), r.edits...)
}

// Created returns the recorded CreateMessage calls in order.
func (r *Rest) Created() []Call {
	var out []Call
	for _, c := range r.Calls() {
		if c.Method == MethodCreateMessage {
			out = append(out, c)
		}
	}
	return out
}

// record stores c and returns the injected error for it, if any.
func (r *Rest) record(c Call, opts []rest.RequestOpt) error {
	var ctx context.Context
	c.Reason, ctx = inspect(opts)
	if ctx != nil {
		_, c.HasDeadline = ctx.Deadline()
		c.CtxDone = ctx.Err() != nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
	r.forbid.check(c)
	if started, ok := r.blocks[c.Method]; ok && ctx != nil {
		r.mu.Unlock()
		started <- struct{}{}
		<-ctx.Done()
		r.mu.Lock()
		return ctx.Err() //nolint:wrapcheck // a fake passing on the context's error, as disgo does
	}
	for _, f := range r.fails {
		if f.method == c.Method && (f.match == nil || f.match(c)) {
			return f.err
		}
	}
	return nil
}

// SetNextMessageID makes the next created message's ID id, the ones after it counting up: a test
// that compares message times sets one of its clock's.
func (r *Rest) SetNextMessageID(id snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID = id - 1
}

// readFiles reads an upload's files, as sending them does.
func readFiles(files []*discord.File) ([]File, error) {
	var out []File
	for _, f := range files {
		var b []byte
		if f.Reader != nil {
			var err error
			if b, err = io.ReadAll(f.Reader); err != nil {
				return nil, err //nolint:wrapcheck // a fake passing on what the reader said
			}
		}
		out = append(out, File{Name: f.Name, Content: string(b)})
	}
	return out, nil
}

// CreateMessage records the message and returns it with a new ID; a second one with the same
// enforced nonce is answered with the first one's message, as Discord does.
func (r *Rest) CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt,
) (*discord.Message, error) {
	if err := checkIDs(mc); err != nil {
		return nil, err
	}
	c := Call{Method: MethodCreateMessage, ChannelID: channelID, Message: &mc}
	var err error
	if c.Files, err = readFiles(mc.Files); err != nil {
		return nil, err
	}
	if err := r.record(c, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if mc.EnforceNonce && mc.Nonce != "" {
		if id, ok := r.nonces[mc.Nonce]; ok {
			m := r.msgs[id]
			return &m, nil
		}
	}
	r.nextID++
	id := r.nextID
	if mc.EnforceNonce && mc.Nonce != "" {
		if r.nonces == nil {
			r.nonces = make(map[string]snowflake.ID)
		}
		r.nonces[mc.Nonce] = id
	}
	m := discord.Message{
		ID: id, ChannelID: channelID, Content: mc.Content, Embeds: mc.Embeds, Flags: mc.Flags,
		Components: mc.Components,
		Author:     discord.User{ID: SelfID, Username: "kei-kun", Bot: true}, Type: discord.MessageTypeDefault,
		Poll: r.pollOf(mc.Poll, id),
	}
	r.setMessageLocked(m)
	return &m, nil
}

// Updated returns the successful UpdateMessage calls in order, with their updates.
func (r *Rest) Updated() []MessageEdit {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]MessageEdit(nil), r.updates...)
}

// RESTError is Discord's answer with an HTTP status and a JSON code (0: none), as disgo returns it.
func RESTError(status int, code rest.JSONErrorCode) error { return restError(status, code) }

func restError(status int, code rest.JSONErrorCode) *rest.Error {
	return &rest.Error{
		Response: &http.Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status))},
		Code:     code,
	}
}

// EditLimitBody is the body of the 429 Discord answers from the 4th quick edit of messages older than an hour
// on, as captured on a test server on 2026-12-26.
const EditLimitBody = `{"message":"Maximum number of edits to messages older than 1 hour reached.","retry_after":2.754,"global":false,"code":30046}`

// ErrEditLimit is that answer as disgo returns it, its Retry-After in whole seconds.
func ErrEditLimit() error {
	e := restError(http.StatusTooManyRequests, rest.JSONErrorCodeMaximumEditsToMessagesOlderThan1HourReached)
	e.Response.Header = http.Header{"Retry-After": {"3"}, "X-Ratelimit-Scope": {"shared"}}
	e.RsBody = []byte(EditLimitBody)
	return e
}

// FormError is the 400 Discord answers for a body it refuses, naming the refused fields as in its
// JSON's errors.
func FormError(errs string) error {
	e := restError(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody)
	e.Errors = []byte(errs)
	return e
}

// ErrUnknownReference is the 400 Discord answers for a reply whose message is gone, as captured on
// a test server on 2026-12-13.
var ErrUnknownReference = FormError(
	`{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE","message":"Unknown message"}]}}`)

// ErrInvalidForm is the 400 Discord answers for a body it refuses, as disgo returns it.
var ErrInvalidForm = &rest.Error{
	Response: &http.Response{StatusCode: http.StatusBadRequest, Status: "400 Bad Request"},
	Code:     rest.JSONErrorCodeInvalidFormBody, Message: "Invalid Form Body",
}

// UpdateMessage records the edit and returns the message with what it changes. Turning a message
// with content into a component layout without emptying the content is refused, as Discord does.
func (r *Rest) UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt,
) (*discord.Message, error) {
	if err := checkIDs(mu); err != nil {
		return nil, err
	}
	c := Call{Method: MethodUpdateMessage, ChannelID: channelID, MessageID: messageID}
	var err error
	if c.Files, err = readFiles(mu.Files); err != nil {
		return nil, err
	}
	if err := r.record(c, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, held := r.msgs[messageID]
	if mu.Flags != nil && mu.Flags.Has(discord.MessageFlagIsComponentsV2) && m.Content != "" && mu.Content == nil {
		return nil, ErrInvalidForm
	}
	r.updates = append(r.updates, MessageEdit{Call: r.calls[len(r.calls)-1], Update: mu})
	if !held {
		m = discord.Message{ID: messageID, ChannelID: channelID}
	}
	if mu.Content != nil {
		m.Content = *mu.Content
	}
	if mu.Embeds != nil {
		m.Embeds = *mu.Embeds
	}
	if mu.Components != nil {
		m.Components = *mu.Components
	}
	if mu.Flags != nil {
		m.Flags = *mu.Flags
	}
	if held {
		r.msgs[messageID] = m
	}
	return &m, nil
}

// DeleteMessage records the delete; a message the fake holds is gone.
func (r *Rest) DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error {
	if err := r.record(Call{Method: MethodDeleteMessage, ChannelID: channelID, MessageID: messageID}, opts); err != nil {
		return err
	}
	r.mu.Lock()
	delete(r.msgs, messageID)
	r.mu.Unlock()
	return nil
}

// ErrAlreadyCrossposted is the 400 Discord answers for a message that is published already.
var ErrAlreadyCrossposted = restError(http.StatusBadRequest, rest.JSONErrorCodeMessageAlreadyCrossposted)

// CrosspostMessage records the call and flags the message the fake holds as published; ErrUnknownMessage without
// one, ErrAlreadyCrossposted the second time.
func (r *Rest) CrosspostMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	if err := r.record(Call{Method: MethodCrosspostMessage, ChannelID: channelID, MessageID: messageID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.msgs[messageID]
	switch {
	case !ok:
		return nil, ErrUnknownMessage
	case m.Flags.Has(discord.MessageFlagCrossposted):
		return nil, ErrAlreadyCrossposted
	}
	m.Flags = m.Flags.Add(discord.MessageFlagCrossposted)
	r.msgs[messageID] = m
	return &m, nil
}

// GetMessage records the read and returns the message the fake holds, or ErrUnknownMessage.
func (r *Rest) GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	if err := r.record(Call{Method: MethodGetMessage, ChannelID: channelID, MessageID: messageID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.msgs[messageID]
	if !ok || m.ChannelID != channelID {
		return nil, ErrUnknownMessage
	}
	r.addReactions(&m)
	return &m, nil
}

// GetMessages records the read and returns the channel's messages the fake holds, newest
// (highest ID) first, at most limit (Discord's default 50 for 0): the newest, with before the newest
// older than it, or with after the oldest ones that follow it. around is ignored.
func (r *Rest) GetMessages(channelID, _, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error) {
	if err := r.record(Call{Method: MethodGetMessages, ChannelID: channelID}, opts); err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = 50
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []discord.Message
	for id := range r.msgs {
		if r.msgs[id].ChannelID == channelID && id > after && (before == 0 || id < before) {
			out = append(out, r.msgs[id])
		}
	}
	slices.SortFunc(out, func(a, b discord.Message) int { return compareIDs(b.ID, a.ID) })
	if n := len(out) - limit; n > 0 && after != 0 {
		out = out[n:]
	} else if n > 0 {
		out = out[:limit]
	}
	return out, nil
}

func compareIDs(a, b snowflake.ID) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Do answers the requests a rest.Rest built over the fake as its client sends (modes.ShadowREST
// over it): GetMessage and GetMessages, through the methods above. Any other endpoint fails.
func (r *Rest) Do(endpoint *rest.CompiledEndpoint, _, rsBody any, opts ...rest.RequestOpt) error {
	u, err := url.Parse(endpoint.URL)
	if err != nil {
		return fmt.Errorf("discordtest: %s: %w", endpoint.URL, err)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	ids := map[string]snowflake.ID{}
	for i := 0; i+1 < len(parts); i++ {
		if id, perr := snowflake.Parse(parts[i+1]); perr == nil {
			ids[parts[i]] = id
		}
	}
	one, isOne := rsBody.(**discord.Message)
	many, isMany := rsBody.(*[]discord.Message)
	switch {
	case endpoint.Endpoint == rest.GetMessage && isOne:
		m, gerr := r.GetMessage(ids["channels"], ids["messages"], opts...)
		if gerr != nil {
			return gerr
		}
		*one = m
		return nil
	case endpoint.Endpoint == rest.GetMessages && isMany:
		limit, after, err := page(u.Query())
		if err != nil {
			return err
		}
		ms, err := r.GetMessages(ids["channels"], 0, 0, after, limit, opts...)
		if err != nil {
			return err
		}
		*many = ms
		return nil
	}
	return fmt.Errorf("discordtest: Do: %s %s not faked", endpoint.Endpoint.Method, endpoint.Endpoint.Route)
}

// page reads GetMessages' limit and after from its query, 0 where absent.
func page(q url.Values) (limit int, after snowflake.ID, err error) {
	if l := q.Get("limit"); l != "" {
		if limit, err = strconv.Atoi(l); err != nil {
			return 0, 0, fmt.Errorf("discordtest: limit %q: %w", l, err)
		}
	}
	if a := q.Get("after"); a != "" {
		if after, err = snowflake.Parse(a); err != nil {
			return 0, 0, fmt.Errorf("discordtest: after %q: %w", a, err)
		}
	}
	return limit, after, nil
}

// BulkDeleteMessages records the bulk delete: the call, and its messages for BulkDeletes.
func (r *Rest) BulkDeleteMessages(channelID snowflake.ID, messageIDs []snowflake.ID, opts ...rest.RequestOpt) error {
	r.mu.Lock()
	r.bulks = append(r.bulks, BulkDeleteCall{ChannelID: channelID, MessageIDs: slices.Clone(messageIDs)})
	r.mu.Unlock()
	if err := r.record(Call{Method: MethodBulkDeleteMessages, ChannelID: channelID}, opts); err != nil {
		return err
	}
	r.mu.Lock()
	for _, id := range messageIDs {
		delete(r.msgs, id)
	}
	r.mu.Unlock()
	return nil
}

// BulkDeleteCall is a recorded bulk delete's channel and messages, failed ones included.
type BulkDeleteCall struct {
	ChannelID  snowflake.ID
	MessageIDs []snowflake.ID
}

// BulkDeletes returns the recorded bulk deletes in order.
func (r *Rest) BulkDeletes() []BulkDeleteCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.bulks)
}

// GetChannelPins returns the channel's pins (Pin) from before before, which disgo sends as whole
// seconds, the newest pin first.
func (r *Rest) GetChannelPins(channelID snowflake.ID, before time.Time, limit int, opts ...rest.RequestOpt) (*discord.ChannelPins, error) {
	if err := r.record(Call{Method: MethodGetChannelPins, ChannelID: channelID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := &discord.ChannelPins{}
	for id, at := range r.pins {
		m, ok := r.msgs[id]
		if ok && m.ChannelID == channelID && (before.IsZero() || at.Before(before.Truncate(time.Second))) {
			out.Items = append(out.Items, discord.MessagePin{PinnedAt: at, Message: m})
		}
	}
	slices.SortFunc(out.Items, func(a, b discord.MessagePin) int {
		return cmp.Or(b.PinnedAt.Compare(a.PinnedAt), compareIDs(a.Message.ID, b.Message.ID))
	})
	if out.HasMore = len(out.Items) > limit; out.HasMore {
		out.Items = out.Items[:limit]
	}
	return out, nil
}

// UpdateChannel records the change (ChannelUpdates) and returns no channel: nothing reads it. Of a
// thread it holds (SetChannel) it sets locked and archived, and refuses any change of one that stays
// archived, as Discord does. With any channel held, one that isn't doesn't exist.
func (r *Rest) UpdateChannel(channelID snowflake.ID, update discord.ChannelUpdate, opts ...rest.RequestOpt) (discord.Channel, error) {
	r.mu.Lock()
	r.chans = append(r.chans, update)
	r.mu.Unlock()
	if err := r.record(Call{Method: MethodUpdateChannel, ChannelID: channelID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h, held := r.held[channelID]
	u, ok := update.(discord.GuildThreadUpdate)
	switch {
	case r.held != nil && !held:
		return nil, ErrUnknownChannel
	case !held, !ok:
		return nil, nil //nolint:nilnil // documented above
	}
	if h.archived && (u.Archived == nil || *u.Archived) {
		return nil, badRequest(rest.JSONErrorCodeOperationOnArchivedThread, "Thread is archived")
	}
	if u.Archived != nil {
		h.archived = *u.Archived
	}
	if u.Locked != nil {
		h.locked = *u.Locked
	}
	return nil, nil //nolint:nilnil // documented above
}

// ChannelUpdates are the changes of the UpdateChannel calls so far, in order.
func (r *Rest) ChannelUpdates() []discord.ChannelUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.chans)
}

// AddBan records the ban and sets it with its reason; a user banned already keeps the ban they
// have, reason included, as on Discord.
func (r *Rest) AddBan(guildID, userID snowflake.ID, deleteSpan time.Duration, opts ...rest.RequestOpt) error {
	if err := r.record(Call{Method: MethodAddBan, GuildID: guildID, UserID: userID, DeleteSpan: deleteSpan}, opts); err != nil {
		return err
	}
	reason, _ := inspect(opts)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, banned := r.bans[userID]; !banned {
		r.setBan(userID, reason)
	}
	return nil
}

// DeleteBan records the unban and lifts the ban, or returns Discord's Unknown Ban error.
func (r *Rest) DeleteBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) error {
	if err := r.record(Call{Method: MethodDeleteBan, GuildID: guildID, UserID: userID}, opts); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, banned := r.bans[userID]; !banned {
		return ErrUnknownBan
	}
	delete(r.bans, userID)
	return nil
}

// UpdateMember records the update and returns a member with the user ID.
func (r *Rest) UpdateMember(guildID, userID snowflake.ID, mu discord.MemberUpdate, opts ...rest.RequestOpt,
) (*discord.Member, error) {
	if err := r.record(Call{Method: MethodUpdateMember, GuildID: guildID, UserID: userID, Member: &mu}, opts); err != nil {
		return nil, err
	}
	return &discord.Member{User: discord.User{ID: userID}, GuildID: guildID}, nil
}

// RemoveMember records the kick.
func (r *Rest) RemoveMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) error {
	return r.record(Call{Method: MethodRemoveMember, GuildID: guildID, UserID: userID}, opts)
}

// RoleChange is a recorded AddMemberRole or RemoveMemberRole call's role, kept beside its Call.
type RoleChange struct {
	UserID, RoleID snowflake.ID
	Add            bool
}

// AddMemberRole records the role given.
func (r *Rest) AddMemberRole(guildID, userID, roleID snowflake.ID, opts ...rest.RequestOpt) error {
	r.noteRole(RoleChange{UserID: userID, RoleID: roleID, Add: true})
	return r.record(Call{Method: MethodAddMemberRole, GuildID: guildID, UserID: userID}, opts)
}

// RemoveMemberRole records the role taken.
func (r *Rest) RemoveMemberRole(guildID, userID, roleID snowflake.ID, opts ...rest.RequestOpt) error {
	r.noteRole(RoleChange{UserID: userID, RoleID: roleID})
	return r.record(Call{Method: MethodRemoveMemberRole, GuildID: guildID, UserID: userID}, opts)
}

func (r *Rest) noteRole(c RoleChange) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roles = append(r.roles, c)
}

// RoleChanges returns the recorded role calls in order, failed ones included.
func (r *Rest) RoleChanges() []RoleChange {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.roles)
}

// GetBan records the fetch and returns the user's ban, or ErrUnknownBan.
func (r *Rest) GetBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Ban, error) {
	if err := r.record(Call{Method: MethodGetBan, GuildID: guildID, UserID: userID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	reason, banned := r.bans[userID]
	if !banned {
		return nil, ErrUnknownBan
	}
	b := &discord.Ban{User: discord.User{ID: userID}}
	if reason != "" {
		b.Reason = &reason
	}
	return b, nil
}

// GetMember records the fetch and returns the member SetMember set, or ErrUnknownMember. Once
// SetGuild set a guild, a guild it didn't set is ErrUnknownGuild.
func (r *Rest) GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error) {
	if err := r.record(Call{Method: MethodGetMember, GuildID: guildID, UserID: userID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.guilds[guildID]; r.guilds != nil && !ok {
		return nil, ErrUnknownGuild
	}
	m, ok := r.members[userID]
	if !ok {
		return nil, ErrUnknownMember
	}
	m.GuildID = guildID
	return &m, nil
}

// GetGuild records the fetch and returns the guild SetGuild set, or ErrUnknownGuild.
func (r *Rest) GetGuild(guildID snowflake.ID, _ bool, opts ...rest.RequestOpt) (*discord.RestGuild, error) {
	if err := r.record(Call{Method: MethodGetGuild, GuildID: guildID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.guilds[guildID]
	if !ok {
		return nil, ErrUnknownGuild
	}
	return &g, nil
}

// GetUser records the fetch and returns the user SetUser set, or ErrUnknownUser.
func (r *Rest) GetUser(userID snowflake.ID, opts ...rest.RequestOpt) (*discord.User, error) {
	if err := r.record(Call{Method: MethodGetUser, UserID: userID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[userID]
	if !ok {
		return nil, ErrUnknownUser
	}
	return &u, nil
}

// CreateDMChannel records the call and returns the user's DM channel, whose ID is the user's,
// so a test finds the DMs it was sent by the user's ID.
func (r *Rest) CreateDMChannel(userID snowflake.ID, opts ...rest.RequestOpt) (*discord.DMChannel, error) {
	if err := r.record(Call{Method: MethodCreateDMChannel, UserID: userID}, opts); err != nil {
		return nil, err
	}
	var ch discord.DMChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":1,"recipients":[{"id":"%d"}]}`, userID, userID), &ch); err != nil {
		return nil, fmt.Errorf("fake DM channel: %w", err)
	}
	return &ch, nil
}

// GetInteractionResponse records the read and returns the original response of the interaction token: a
// message the fake holds from the first read on, with a new ID, until it is deleted.
func (r *Rest) GetInteractionResponse(_ snowflake.ID, token string, opts ...rest.RequestOpt) (*discord.Message, error) {
	if err := r.record(Call{Method: MethodGetInteractionResponse}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.answers[token]; !ok {
		r.nextID++
		if r.answers == nil {
			r.answers = map[string]snowflake.ID{}
		}
		r.answers[token] = r.nextID
		r.setMessageLocked(discord.Message{ID: r.nextID})
	}
	m, ok := r.msgs[r.answers[token]]
	if !ok {
		return nil, ErrUnknownMessage
	}
	return &m, nil
}

// DeleteInteractionResponse records the delete of the original response; one read before is gone from the
// fake, and unknown when it was deleted already.
func (r *Rest) DeleteInteractionResponse(_ snowflake.ID, token string, opts ...rest.RequestOpt) error {
	if err := r.record(Call{Method: MethodDeleteInteractionResponse}, opts); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.answers[token]
	if _, there := r.msgs[id]; ok && !there {
		return ErrUnknownMessage
	}
	delete(r.msgs, id)
	return nil
}

// UpdateInteractionResponse records the edit of the original response, which is unknown when it was read
// before (GetInteractionResponse) and deleted.
func (r *Rest) UpdateInteractionResponse(_ snowflake.ID, token string, mu discord.MessageUpdate,
	opts ...rest.RequestOpt,
) (*discord.Message, error) {
	if err := checkIDs(mu); err != nil {
		return nil, err
	}
	if err := r.record(Call{Method: MethodUpdateInteractionResponse}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.answers[token]; ok {
		if _, there := r.msgs[id]; !there {
			return nil, ErrUnknownMessage
		}
	}
	r.edits = append(r.edits, mu)
	return &discord.Message{}, nil
}

// CreateFollowupMessage records the follow-up and returns it with a new ID.
func (r *Rest) CreateFollowupMessage(_ snowflake.ID, _ string, mc discord.MessageCreate,
	opts ...rest.RequestOpt,
) (*discord.Message, error) {
	if err := checkIDs(mc); err != nil {
		return nil, err
	}
	if err := r.record(Call{Method: MethodCreateFollowupMessage, Message: &mc}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.nextID++
	id := r.nextID
	r.mu.Unlock()
	return &discord.Message{ID: id, Content: mc.Content}, nil
}

// LeaveGuild records the leave.
func (r *Rest) LeaveGuild(guildID snowflake.ID, opts ...rest.RequestOpt) error {
	return r.record(Call{Method: MethodLeaveGuild, GuildID: guildID}, opts)
}

// RequestContext is the context a call's options carry (rest.WithCtx), nil if none, for fakes
// of other REST interfaces that honour it.
func RequestContext(opts []rest.RequestOpt) context.Context {
	_, ctx := inspect(opts)
	return ctx
}

// RequestReason is the audit log reason a call's options carry (rest.WithReason), "" if none.
func RequestReason(opts []rest.RequestOpt) string {
	reason, _ := inspect(opts)
	return reason
}

// RequestCtx is the context opts carry (rest.WithCtx), nil without one.
func RequestCtx(opts []rest.RequestOpt) context.Context {
	_, ctx := inspect(opts)
	return ctx
}

// inspect applies request options to a scratch request config and reads back the audit log
// reason and the context given (nil if none). disgo's config type is unexported, so this goes
// through reflection; if disgo changes it, this panics in every test that records a call, which
// is the loud failure wanted.
func inspect(opts []rest.RequestOpt) (reason string, ctx context.Context) {
	if len(opts) == 0 {
		return "", nil
	}
	cfg := reflect.New(reflect.TypeOf(opts[0]).In(0).Elem())
	rq := &http.Request{Header: http.Header{}, URL: &url.URL{}}
	cfg.Elem().FieldByName("Request").Set(reflect.ValueOf(rq))
	for _, opt := range opts {
		reflect.ValueOf(opt).Call([]reflect.Value{cfg})
	}
	if c, ok := cfg.Elem().FieldByName("Ctx").Interface().(context.Context); ok && c != nil {
		ctx = c
	}
	// WithReason query-escapes the reason and turns the escaped spaces back into spaces.
	raw := rq.Header.Get("X-Audit-Log-Reason")
	reason, err := url.QueryUnescape(strings.ReplaceAll(raw, " ", "+"))
	if err != nil {
		reason = raw
	}
	return reason, ctx
}

// SetGuildCommands records the overwrite, keeps cmds for GuildCommands and returns no
// commands. The application ID is ignored.
func (r *Rest) SetGuildCommands(_, guildID snowflake.ID, cmds []discord.ApplicationCommandCreate,
	opts ...rest.RequestOpt,
) ([]discord.ApplicationCommand, error) {
	if err := r.record(Call{Method: MethodSetGuildCommands, GuildID: guildID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmds == nil {
		r.cmds = map[snowflake.ID][]discord.ApplicationCommandCreate{}
	}
	r.cmds[guildID] = cmds
	return []discord.ApplicationCommand{}, nil
}

// GuildCommands is what the last SetGuildCommands that went through set for guildID.
func (r *Rest) GuildCommands(guildID snowflake.ID) []discord.ApplicationCommandCreate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cmds[guildID]
}

// SetEmojis makes GetEmojis return list for guildID; CreateEmoji appends to it.
func (r *Rest) SetEmojis(guildID snowflake.ID, list []discord.Emoji) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.emojis == nil {
		r.emojis = map[snowflake.ID][]discord.Emoji{}
	}
	r.emojis[guildID] = slices.Clone(list)
}

// SetEmojiCreator makes CreateEmoji's emoji name userID as their creator (Discord's "user"),
// as Discord does for the bot that created it.
func (r *Rest) SetEmojiCreator(userID snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creator = userID
}

// Emojis are guildID's emoji: SetEmojis's and the ones CreateEmoji added.
func (r *Rest) Emojis(guildID snowflake.ID) []discord.Emoji {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.emojis[guildID])
}

// EmojiCreates are the CreateEmoji calls' emoji in order, failed ones included.
func (r *Rest) EmojiCreates() []discord.EmojiCreate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.creates)
}

// GetEmojis records the fetch and returns guildID's emoji.
func (r *Rest) GetEmojis(guildID snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error) {
	if err := r.record(Call{Method: MethodGetEmojis, GuildID: guildID}, opts); err != nil {
		return nil, err
	}
	return r.Emojis(guildID), nil
}

// CreateEmoji records the create and adds the emoji with a new ID: animated when the image is a
// GIF data URI, its creator SetEmojiCreator's user. Neither the image nor the slots are checked.
func (r *Rest) CreateEmoji(guildID snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt,
) (*discord.Emoji, error) {
	err := r.record(Call{Method: MethodCreateEmoji, GuildID: guildID}, opts)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creates = append(r.creates, ec)
	if err != nil {
		return nil, err
	}
	r.nextID++
	e := discord.Emoji{
		ID: r.nextID, Name: ec.Name, Available: true, GuildID: guildID,
		Animated: strings.HasPrefix(ec.Image.String(), "data:image/gif"),
	}
	if r.creator != 0 {
		e.Creator = &discord.User{ID: r.creator}
	}
	if r.emojis == nil {
		r.emojis = map[snowflake.ID][]discord.Emoji{}
	}
	r.emojis[guildID] = append(r.emojis[guildID], e)
	return &e, nil
}

// errUnknownEmoji is what UpdateEmoji and DeleteEmoji return for an emoji the fake doesn't
// hold: Discord's 404 Unknown Emoji.
var errUnknownEmoji = notFound(rest.JSONErrorCodeUnknownEmoji, "Unknown Emoji")

// EmojiWrites are the UpdateEmoji and DeleteEmoji calls in order, failed ones included.
func (r *Rest) EmojiWrites() []EmojiWrite {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.writes)
}

// UpdateEmoji records the edit and applies it to the emoji held: its name, its roles (an empty
// list clears them); an emoji the fake doesn't hold answers 10014.
func (r *Rest) UpdateEmoji(guildID, emojiID snowflake.ID, eu discord.EmojiUpdate, opts ...rest.RequestOpt,
) (*discord.Emoji, error) {
	err := r.record(Call{Method: MethodUpdateEmoji, GuildID: guildID}, opts)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, EmojiWrite{Method: MethodUpdateEmoji, ID: emojiID, Update: &eu})
	if err != nil {
		return nil, err
	}
	list := r.emojis[guildID]
	i := slices.IndexFunc(list, func(e discord.Emoji) bool { return e.ID == emojiID })
	if i < 0 {
		return nil, errUnknownEmoji
	}
	e := list[i]
	if eu.Name != nil {
		e.Name = *eu.Name
	}
	if eu.Roles != nil {
		e.Roles = slices.Clone(*eu.Roles)
		if len(e.Roles) == 0 {
			e.Roles = nil
		}
	}
	list = slices.Clone(list)
	list[i] = e
	r.emojis[guildID] = list
	return &e, nil
}

// DeleteEmoji records the delete and removes the emoji; one the fake doesn't hold answers
// 10014.
func (r *Rest) DeleteEmoji(guildID, emojiID snowflake.ID, opts ...rest.RequestOpt) error {
	err := r.record(Call{Method: MethodDeleteEmoji, GuildID: guildID}, opts)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, EmojiWrite{Method: MethodDeleteEmoji, ID: emojiID})
	if err != nil {
		return err
	}
	list := r.emojis[guildID]
	i := slices.IndexFunc(list, func(e discord.Emoji) bool { return e.ID == emojiID })
	if i < 0 {
		return errUnknownEmoji
	}
	r.emojis[guildID] = slices.Delete(slices.Clone(list), i, i+1)
	return nil
}

// AddAuditEntries writes entries to the audit log GetAuditLog reads.
func (r *Rest) AddAuditEntries(entries ...discord.AuditLogEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.audit = append(r.audit, entries...)
}

// GetAuditLog implements rest.Rest over AddAuditEntries for the form with after: the entries of
// actionType past it, oldest first, at most limit.
func (r *Rest) GetAuditLog(guildID, _ snowflake.ID, actionType discord.AuditLogEvent, _, after snowflake.ID, limit int,
	opts ...rest.RequestOpt,
) (*discord.AuditLog, error) {
	if err := r.record(Call{Method: MethodGetAuditLog, GuildID: guildID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := &discord.AuditLog{}
	for i := range r.audit {
		if r.audit[i].ActionType == actionType && r.audit[i].ID > after {
			out.AuditLogEntries = append(out.AuditLogEntries, r.audit[i])
		}
	}
	slices.SortFunc(out.AuditLogEntries, func(a, b discord.AuditLogEntry) int { return compareIDs(a.ID, b.ID) })
	out.AuditLogEntries = out.AuditLogEntries[:min(limit, len(out.AuditLogEntries))]
	return out, nil
}
