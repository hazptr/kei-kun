package autoresp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's image reader state and its test of a rule on an image (ADR 0028 §10).

const (
	// maxImageTests is how many image tests run at once, each holding its file.
	maxImageTests = 4
	// imageTestTimeout bounds one: the upload, the wait for the reader and the read.
	imageTestTimeout = time.Minute
	// maxTestRule bounds the form's rule part: a pattern and a response, escaped as JSON.
	maxTestRule = 64 << 10
)

// imageReader answers GET /image-reader.
func (m *Module) imageReader(*http.Request) (ImageReader, error) {
	return ImageReader{State: readerState(m.images.State())}, nil
}

func readerState(s imagetext.State) ReaderState {
	switch s {
	case imagetext.StateRunning:
		return ReaderStateRunning
	case imagetext.StateNoAVX2:
		return ReaderStateNoAVX2
	case imagetext.StateNotRunning:
	}
	return ReaderStateNotRunning
}

// testImage answers POST /test-image: the unsaved rule's matcher and response on the text read in
// the uploaded image. Neither is kept.
func (m *Module) testImage(w http.ResponseWriter, r *http.Request) {
	out, err := m.runImageTest(r)
	if err != nil {
		m.writeError(w, r, m.answer(r, err))
		return
	}
	if err := webapi.WriteJSON(w, http.StatusOK, out); err != nil {
		m.log.WarnContext(r.Context(), "write image test answer", slog.Any("err", err))
	}
}

func (m *Module) runImageTest(r *http.Request) (Tested, error) {
	select {
	case m.testing <- struct{}{}:
		defer func() { <-m.testing }()
	default:
		return Tested{}, imageRefused(msgImageBusy())
	}
	if m.images.State() != imagetext.StateRunning {
		return Tested{}, imageRefused(msgImageReaderOff())
	}
	req, file, err := readImageTest(r)
	if err != nil {
		return Tested{}, err
	}
	response := cleanResponse(req.Response)
	pattern := plain(req.Pattern)
	_, bad := cleanPattern(req.MatchType, pattern, req.IgnoreCase)
	var mt imageMatcher
	if len(bad) == 0 {
		mt, bad = cleanImagePattern(req.MatchType, pattern)
	}
	bad.add(fieldResponse, responseLong(response))
	if len(bad) > 0 {
		return Tested{}, bad
	}
	text, err := m.images.Read(r.Context(), file)
	switch {
	case errors.Is(err, imagetext.ErrNotRunning):
		return Tested{}, imageRefused(msgImageReaderOff())
	case errors.Is(err, imagetext.ErrBusy):
		return Tested{}, imageRefused(msgImageBusy())
	case errors.Is(err, imagetext.ErrRefused):
		return Tested{}, imageRefused(msgImageUnreadable())
	case err != nil:
		return Tested{}, err //nolint:wrapcheck // the service names the step
	}
	out := noMatch()
	s := newImageSubject(text.Lines)
	if mt.match(&s) {
		pkg := ""
		if req.ShowExtension {
			pkg = m.onScreen(text.Lines)
		}
		out = m.tested(r, response, mt.captures(&s), pkg)
	}
	for _, l := range text.Lines {
		out.Lines = append(out.Lines, ReadLine(l))
	}
	return out, nil
}

// readImageTest reads the test's multipart form: the rule (JSON, a Test) and the image. Anything
// else is 400, an image over the reader's limit 409 refused.
func readImageTest(r *http.Request) (req Test, file []byte, err error) {
	bad := &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	mr, err := r.MultipartReader()
	if err != nil {
		return Test{}, nil, bad
	}
	var rule []byte
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Test{}, nil, readError(err, bad)
		}
		switch name := part.FormName(); {
		case name == ImageTestRule && rule == nil:
			rule, err = readPart(part, maxTestRule, bad)
		case name == ImageTestFile && file == nil:
			file, err = readPart(part, imagetext.MaxBytes, imageRefused(msgImageTooBig(core.Size(imagetext.MaxBytes))))
		default:
			err = bad // unknown or repeated
		}
		if err != nil {
			return Test{}, nil, err
		}
	}
	if rule == nil || file == nil {
		return Test{}, nil, bad
	}
	dec := json.NewDecoder(bytes.NewReader(rule))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return Test{}, nil, bad
	}
	return req, file, nil
}

// readPart reads a part of at most limit bytes; tooLong answers a longer one, 400 an empty one.
func readPart(part io.Reader, limit int64, tooLong error) ([]byte, error) {
	bad := &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	b, err := io.ReadAll(io.LimitReader(part, limit+1)) // one more, so a longer part shows by its length
	switch {
	case err != nil:
		return nil, readError(err, bad)
	case int64(len(b)) > limit:
		return nil, tooLong
	case len(b) == 0:
		return nil, bad
	}
	return b, nil
}

// imageRefused is an image that can't be tested, 409 with the reason.
func imageRefused(msg core.Msg) error {
	return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msg}
}
