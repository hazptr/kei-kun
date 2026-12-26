package apicli

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"mime/multipart"
	"unicode/utf8"
)

// form is a request that is no JSON: a form with a file.
type form struct {
	kind string // its content type
	data []byte
}

// request is the command's fields and what is sent: them, or the form they are in. Both are nil for a
// request without a body.
func (c *client) request(ctx context.Context, cmd *Command, l *line, before []byte) (body, send any, err error) {
	if cmd.Fields != nil {
		if body, err = c.body(ctx, cmd, l, before); err != nil {
			return nil, nil, err
		}
	}
	if cmd.Upload == 0 {
		return body, body, nil
	}
	send, err = c.upload(cmd, body)
	return body, send, err
}

// upload is the form of body's fields, an object, and the file on standard input. All of it is read before
// anything is sent, so a stream that fails sends nothing. The file is the last part: what says how to read
// it, a dry run first of all, is there before it.
func (c *client) upload(cmd *Command, body any) (form, error) {
	file, err := c.input(cmd.Upload)
	if err != nil {
		return form{}, err
	}
	if cutOff(file) {
		return form{}, usagef("standard input is no whole JSON file")
	}
	fields, _ := body.(object)
	var b bytes.Buffer
	w := multipart.NewWriter(&b) // a bytes.Buffer takes everything
	for i := range cmd.Fields {
		if v, ok := fields[cmd.Fields[i].Name]; ok {
			_ = w.WriteField(cmd.Fields[i].Name, fmt.Sprint(v))
		}
	}
	part, _ := w.CreateFormFile("file", "file")
	_, _ = part.Write(file)
	_ = w.Close()
	if int64(b.Len()) > cmd.Upload { // the bot would hang up while it is sent
		return form{}, fmt.Errorf("standard input over %s", sizeOf(cmd.Upload))
	}
	return form{w.FormDataContentType(), b.Bytes()}, nil
}

// cutOff reports whether file starts as JSON and isn't one whole value in UTF-8 with each name once: a
// stream that ended early, or two files in one, of which a reader could take the first. Half a character
// written as an escape is let through, as exports have it in names cut to a length.
func cutOff(file []byte) bool {
	start := bytes.TrimSpace(file)[0] // input refuses an empty one
	if start != '{' && start != '[' {
		return false
	}
	return !utf8.Valid(file) || !jsontext.Value(file).IsValid(jsontext.AllowInvalidUTF8(true))
}
