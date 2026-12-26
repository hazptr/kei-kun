package autoresp

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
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
func (m *Module) testImage(w http.ResponseWriter, r *http.Request) error {
	out, err := m.runImageTest(r)
	if err != nil {
		return m.answer(r, err)
	}
	return webapi.WriteJSON(w, http.StatusOK, out) //nolint:wrapcheck // names the write
}

func (m *Module) runImageTest(r *http.Request) (Tested, error) {
	select {
	case m.testing <- struct{}{}:
		defer func() { <-m.testing }()
	default:
		return Tested{}, conflict(msgImageBusy())
	}
	if m.images.State() != imagetext.StateRunning {
		return Tested{}, conflict(msgImageReaderOff())
	}
	req, file, err := readImageTest(r)
	if err != nil {
		return Tested{}, err
	}
	pattern := plain(req.Pattern)
	_, bad := cleanPattern(req.MatchType, pattern, req.IgnoreCase)
	var mt imageMatcher
	if len(bad) == 0 {
		mt, bad = cleanImagePattern(req.MatchType, pattern)
	}
	a, answerBad := m.testAnswer(r, &req)
	bad = append(bad, answerBad...)
	if refused := bad.Err(); refused != nil {
		return Tested{}, refused
	}
	text, err := m.images.Read(r.Context(), file)
	switch {
	case errors.Is(err, imagetext.ErrNotRunning):
		return Tested{}, conflict(msgImageReaderOff())
	case errors.Is(err, imagetext.ErrBusy):
		return Tested{}, conflict(msgImageBusy())
	case errors.Is(err, imagetext.ErrRefused):
		return Tested{}, conflict(msgImageUnreadable())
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
		out = m.tested(r, a, mt.captures(&s), pkg)
	}
	for _, l := range text.Lines {
		out.Lines = append(out.Lines, ReadLine(l))
	}
	return out, nil
}

// readImageTest reads the test's multipart form: the rule (JSON, a Test) and the image. Anything
// else is 400, an image over the reader's limit 409 refused.
func readImageTest(r *http.Request) (req Test, file []byte, err error) {
	var rule []byte
	if err := webapi.ReadForm(r, func(p *multipart.Part) (err error) {
		switch p.FormName() {
		case ImageTestRule:
			rule, err = webapi.ReadPart(p, maxTestRule, webapi.BadRequest())
		case ImageTestFile:
			file, err = webapi.ReadPart(p, imagetext.MaxBytes, conflict(msgImageTooBig(core.Size(imagetext.MaxBytes))))
		default:
			err = webapi.BadRequest()
		}
		return err
	}, ImageTestRule, ImageTestFile); err != nil {
		return Test{}, nil, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	dec := json.NewDecoder(bytes.NewReader(rule))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || len(file) == 0 {
		return Test{}, nil, webapi.BadRequest()
	}
	return req, file, nil
}

// conflict is an upload that can't be used, 409 refused with the reason.
func conflict(msg core.Msg) error {
	return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msg}
}
