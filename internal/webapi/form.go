package webapi

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
)

// ReadForm gives each part of r's multipart form to read, as it arrives. A part sent twice, one of
// required missing or a body that isn't such a form is 400 bad_request, a body past its limit 413
// too_large. An error of read's ends it: an *Error as it is, any other as 400 bad_request.
func ReadForm(r *http.Request, read func(p *multipart.Part) error, required ...string) error {
	mr, err := r.MultipartReader()
	if err != nil {
		return BadRequest()
	}
	seen := map[string]bool{}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err == nil {
			if seen[p.FormName()] {
				return BadRequest()
			}
			seen[p.FormName()] = true
			err = read(p)
		}
		if err != nil {
			return formError(err)
		}
	}
	for _, name := range required {
		if !seen[name] {
			return BadRequest()
		}
	}
	return nil
}

// formError is the answer to a form that didn't read.
func formError(err error) error {
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return &Error{Status: http.StatusRequestEntityTooLarge, Code: CodeTooLarge}
	}
	if e, ok := errors.AsType[*Error](err); ok && e != nil {
		return e
	}
	return BadRequest()
}

// ReadPart reads a part of at most limit bytes; a longer one is tooLong.
func ReadPart(p io.Reader, limit int64, tooLong error) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(p, limit+1)) // one more, so a longer part shows by its length
	if err != nil {
		return nil, fmt.Errorf("read form part: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, tooLong
	}
	return b, nil
}

// ReadFlag reads a part that is a bool.
func ReadFlag(p io.Reader) (bool, error) {
	const longest = 5 // "false"
	b, err := ReadPart(p, longest, BadRequest())
	if err != nil {
		return false, err
	}
	v, err := strconv.ParseBool(string(b))
	if err != nil {
		return false, BadRequest()
	}
	return v, nil
}
