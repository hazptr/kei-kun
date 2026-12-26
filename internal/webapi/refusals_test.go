package webapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// brackets renders a message as its English text in brackets.
type brackets struct{}

func (brackets) Text(m core.Msg) string { return "[" + m.English() + "]" }

// TestRefusals: no message is no refusal and no error; the answer has the first message and every field in
// order, with the message's ID as its code, also out of a wrapped error.
func TestRefusals(t *testing.T) {
	t.Parallel()
	var bad webapi.Refusals
	bad.Add("name", core.Msg{})
	if err := bad.Err(); len(bad) != 0 || err != nil {
		t.Fatalf("no message: %+v, %v", bad, err)
	}
	bad.Add("b", core.MsgNotAllowed())
	bad.Add("", core.Literal("Full."))
	bad.Add("a", core.MsgNotAllowed())
	got, ok := errors.AsType[webapi.Refusals](fmt.Errorf("save: %w", bad.Err()))
	if !ok || got.Error() != "refused: "+core.MsgNotAllowed().English() {
		t.Fatalf("error %v, %v", got, ok)
	}
	e, ok := errors.AsType[*webapi.Error](got.Answer(brackets{}))
	if !ok || e.Status != http.StatusUnprocessableEntity || e.Code != webapi.CodeValidation || e.Msg.ID != core.MsgNotAllowed().ID {
		t.Fatalf("answer %+v", e)
	}
	id, text := string(core.MsgNotAllowed().ID), "["+core.MsgNotAllowed().English()+"]"
	if want := []webapi.FieldError{{Field: "b", Code: id, Message: text}, {Message: "[Full.]"}, {Field: "a", Code: id, Message: text}}; !reflect.DeepEqual(e.Fields, want) {
		t.Errorf("fields %+v, want %+v", e.Fields, want)
	}
}
