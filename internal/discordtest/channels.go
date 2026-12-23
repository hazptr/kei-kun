package discordtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// heldChannel is a server channel or thread as the fake Discord has it.
type heldChannel struct {
	data             map[string]any // as Discord sends it, but for the fields below
	overwrites       []discord.PermissionOverwrite
	locked, archived bool // a thread's
}

// SetChannel makes the fake hold the server channel or thread data, as Discord sends it: GetChannel
// returns it with what the permission overwrite calls, and UpdateChannel of a thread, made of it.
func (r *Rest) SetChannel(data string) error {
	c, err := decodeChannel([]byte(data))
	if err != nil {
		return err
	}
	h := &heldChannel{overwrites: c.PermissionOverwrites()}
	if err = json.Unmarshal([]byte(data), &h.data); err != nil {
		return fmt.Errorf("channel: %w", err)
	}
	if th, ok := c.(discord.GuildThread); ok {
		h.locked, h.archived = th.ThreadMetadata.Locked, th.ThreadMetadata.Archived
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held == nil {
		r.held = map[snowflake.ID]*heldChannel{}
	}
	r.held[c.ID()] = h
	return nil
}

func decodeChannel(data []byte) (discord.GuildChannel, error) {
	var u discord.UnmarshalChannel
	if err := json.Unmarshal(data, &u); err != nil {
		return nil, fmt.Errorf("channel: %w", err)
	}
	c, ok := u.Channel.(discord.GuildChannel)
	if !ok {
		return nil, fmt.Errorf("no server channel: %s", data)
	}
	return c, nil
}

// RemoveChannel deletes a held channel.
func (r *Rest) RemoveChannel(id snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.held, id)
}

// Overwrites are a held channel's permission overwrites, sorted by ID; nil for one it doesn't hold.
func (r *Rest) Overwrites(id snowflake.ID) []discord.PermissionOverwrite {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.held[id]
	if !ok {
		return nil
	}
	out := slices.Clone(h.overwrites)
	slices.SortFunc(out, func(a, b discord.PermissionOverwrite) int { return compareIDs(a.ID(), b.ID()) })
	return out
}

// SetOverwrite gives a held channel the overwrite o in place of the one for the same role or member,
// as someone else would.
func (r *Rest) SetOverwrite(channelID snowflake.ID, o discord.PermissionOverwrite) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.held[channelID]
	h.drop(o.ID())
	h.overwrites = append(h.overwrites, o)
}

// DropOverwrite deletes a held channel's overwrite, as someone else would, or Discord with its role.
func (r *Rest) DropOverwrite(channelID, id snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.held[channelID].drop(id)
}

// drop deletes the overwrite for id; false without one.
func (h *heldChannel) drop(id snowflake.ID) bool {
	n := len(h.overwrites)
	h.overwrites = slices.DeleteFunc(h.overwrites, func(o discord.PermissionOverwrite) bool { return o.ID() == id })
	return len(h.overwrites) != n
}

// Thread is a held thread's state.
func (r *Rest) Thread(id snowflake.ID) (locked, archived bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.held[id]
	return h.locked, h.archived
}

// SetThread gives a held thread that state, as someone else would.
func (r *Rest) SetThread(id snowflake.ID, locked, archived bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.held[id].locked, r.held[id].archived = locked, archived
}

// GetChannel returns a held channel, else ErrUnknownChannel.
func (r *Rest) GetChannel(channelID snowflake.ID, opts ...rest.RequestOpt) (discord.Channel, error) {
	if err := r.record(Call{Method: MethodGetChannel, ChannelID: channelID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.held[channelID]
	if !ok {
		return nil, ErrUnknownChannel
	}
	h.data["permission_overwrites"] = h.overwrites
	if meta, ok := h.data["thread_metadata"].(map[string]any); ok {
		meta["locked"], meta["archived"] = h.locked, h.archived
	}
	data, err := json.Marshal(h.data)
	if err != nil {
		return nil, fmt.Errorf("channel: %w", err)
	}
	return decodeChannel(data)
}

// UpdatePermissionOverwrite sets an overwrite of a held channel, in full.
func (r *Rest) UpdatePermissionOverwrite(channelID, overwriteID snowflake.ID, update discord.PermissionOverwriteUpdate,
	opts ...rest.RequestOpt,
) error {
	if err := r.record(Call{Method: MethodUpdatePermissionOverwrite, ChannelID: channelID, UserID: overwriteID}, opts); err != nil {
		return err
	}
	var o discord.PermissionOverwrite
	switch u := update.(type) {
	case discord.RolePermissionOverwriteUpdate:
		o = discord.RolePermissionOverwrite{RoleID: overwriteID, Allow: permissions(u.Allow), Deny: permissions(u.Deny)}
	case discord.MemberPermissionOverwriteUpdate:
		o = discord.MemberPermissionOverwrite{UserID: overwriteID, Allow: permissions(u.Allow), Deny: permissions(u.Deny)}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.held[channelID]
	if !ok {
		return ErrUnknownChannel
	}
	h.drop(overwriteID)
	h.overwrites = append(h.overwrites, o)
	return nil
}

// permissions is *p, none for nil.
func permissions(p *discord.Permissions) discord.Permissions {
	if p == nil {
		return 0
	}
	return *p
}

// DeletePermissionOverwrite deletes an overwrite of a held channel.
func (r *Rest) DeletePermissionOverwrite(channelID, overwriteID snowflake.ID, opts ...rest.RequestOpt) error {
	if err := r.record(Call{Method: MethodDeletePermissionOverwrite, ChannelID: channelID, UserID: overwriteID}, opts); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.held[channelID]
	switch {
	case !ok:
		return ErrUnknownChannel
	case !h.drop(overwriteID):
		return notFound(rest.JSONErrorCodeUnknownPermissionOverwrite, "Unknown Permission Overwrite")
	}
	return nil
}

// badRequest is the 400 Discord answers a change it doesn't take, as disgo returns it.
func badRequest(code rest.JSONErrorCode, msg string) error {
	return &rest.Error{
		Response: &http.Response{StatusCode: http.StatusBadRequest, Status: "400 Bad Request"},
		Code:     code, Message: msg,
	}
}
