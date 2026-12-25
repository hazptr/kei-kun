package modlog

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/logpost"
)

// The copies in the log channel (ADR 0013 §16), if attachment_uploads is on: the post of a deleted message, or of
// files taken off one, goes out as any other, and an edit then adds the files. So no post waits
// for its files or is lost with them. Discord's limit on edits is the channel's, though: a case's edit waits for an
// upload there, and the posts behind it too, when messages and cases are logged in one channel.

const (
	// uploadQueueMax is how many posts wait for their files at most; one more stays without.
	uploadQueueMax = 500
	// uploadMaxFiles is how many files Discord takes in a message.
	uploadMaxFiles = 10
	// uploadMaxBytes is the most one post's files hold together. Discord takes 20 MiB a file in any server,
	// more in a boosted one, and 25 MiB a request.
	uploadMaxBytes = 20 << 20
	// uploadTimeout bounds one edit with its files. It is under logpost's 30 seconds, as Discord's rate
	// limit makes that channel's other edits (a case's post) wait for it.
	uploadTimeout = 20 * time.Second
	// copyWithin is how long after a message was sent its files may still be on their way into the
	// database: a post waits that long for them, looking every copyLookEvery.
	copyWithin    = time.Minute
	copyLookEvery = time.Second
)

// upload is a post whose message's files are to be added.
type upload struct {
	channelID snowflake.ID // of the post
	postID    snowflake.ID
	messageID snowflake.ID // the logged message
	files     []Attachment // as the post lists them
	embed     postEmbed
}

// postEmbed builds a post's embed over the files it is about; copies as DeleteEmbed's.
type postEmbed func(files []Attachment, copies string) discord.Embed

// uploads reports whether the posts show pictures and files themselves.
func (s *Module) uploads() bool { return s.copies.on() && s.settings.Current().AttachmentUploads }

// postFiles posts embed, listing files, to the messages log, and has the files' copies added to the post when there
// may be some and they are to be there: uploads and copies are on, and an entry shows them.
func (s *Module) postFiles(ctx context.Context, sc scope, messageID snowflake.ID, files []Attachment, copies string, embed postEmbed) {
	p := logpost.Post{Embeds: []discord.Embed{embed(files, copies)}}
	if sc.record && s.uploads() && slices.ContainsFunc(files, func(a Attachment) bool { return !a.Forwarded }) {
		p.MayShare = true
		p.OnPosted = func(ctx context.Context, postID snowflake.ID) {
			s.copies.enqueueUpload(ctx, upload{channelID: sc.logCh, postID: postID, messageID: messageID, files: files, embed: embed})
		}
	}
	s.posts.Enqueue(ctx, sc.logCh, p)
}

// enqueueUpload queues u without blocking logpost's sender.
func (c *copier) enqueueUpload(ctx context.Context, u upload) {
	select {
	case c.uploads <- u:
	default: // at most as often as Discord takes posts, so each may be logged
		c.log.WarnContext(ctx, "upload queue full, log post without its files", slog.Uint64("message", uint64(u.messageID)))
	}
}

// upload adds the files to the queued posts, one post after the other, until ctx ends.
func (c *copier) upload(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case u := <-c.uploads:
			if err := c.addFiles(ctx, u); err != nil && ctx.Err() == nil {
				c.log.WarnContext(ctx, "log post without its files", slog.Uint64("message", uint64(u.messageID)), slog.Any("err", err))
			}
		}
	}
}

// addFiles edits u's post: the copies stored now as files, as far as they fit.
func (c *copier) addFiles(ctx context.Context, u upload) error {
	copies, err := c.settled(ctx, u)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	var files []*discord.File
	var described []discord.AttachmentUpdate // each file, or Discord may not add it
	listed := slices.Clone(u.files)
	room := int64(uploadMaxBytes)
	for i := range listed {
		a := &listed[i]
		f, ok := copies[a.ID]
		if !ok || a.Forwarded || f.messageID != u.messageID || f.state != CopyStored ||
			f.size <= 0 || f.size > room || len(files) == uploadMaxFiles {
			continue
		}
		room -= f.size
		a.Uploaded = true
		d := discord.AttachmentCreate{ID: len(files)}
		if a.Spoiler {
			d = d.WithSpoiler(true)
		}
		described = append(described, d)
		files = append(files, discord.NewFile(uploadName(f.filename), "", &fileReader{
			size: f.size, part: func(first, n int) ([]byte, error) { return readPart(ctx, c.db, f.sum, first, n) },
		}))
	}
	if len(files) == 0 {
		return nil
	}
	if err := c.posts.EditNow(ctx, u.channelID, u.postID, discord.MessageUpdate{
		Embeds: &[]discord.Embed{u.embed(listed, c.page(u.messageID))}, Files: files, Attachments: &described,
	}); err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	return nil
}

// settled reads what became of u's files, once each has a row or copyWithin has passed since the
// message was sent: one without a row by then has no copy coming.
func (c *copier) settled(ctx context.Context, u upload) (map[snowflake.ID]copyInfo, error) {
	var ids []snowflake.ID
	for _, a := range u.files {
		if !a.Forwarded {
			ids = append(ids, a.ID)
		}
	}
	for {
		copies, err := copiesOf(ctx, c.db, ids)
		if err != nil {
			return nil, err
		}
		if len(copies) == len(ids) || c.now().Sub(u.messageID.Time()) >= copyWithin {
			return copies, nil
		}
		if err := c.wait(ctx, copyLookEvery); err != nil {
			return nil, fmt.Errorf("wait for the copies: %w", err)
		}
	}
}

// uploadName is downloadName without the quote, which would end the name in the upload's header.
func uploadName(name string) string { return strings.ReplaceAll(downloadName(name), `"`, "_") }
