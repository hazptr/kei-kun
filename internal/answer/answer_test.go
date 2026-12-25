package answer

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
)

// TestText: what Discord gets says the text, to its reader alone, and pings nobody.
func TestText(t *testing.T) {
	t.Parallel()
	var created discord.MessageCreate
	if err := Text(func(mc discord.MessageCreate, _ ...rest.RequestOpt) error { created = mc; return nil }, "<@1> hi", "answer"); err != nil {
		t.Fatal(err)
	}
	var edited discord.MessageUpdate
	var opts int
	if err := Edit(func(mu discord.MessageUpdate, o ...rest.RequestOpt) (*discord.Message, error) {
		edited, opts = mu, len(o)
		return &discord.Message{}, nil
	}, Edited("<@1> hi"), "answer", rest.WithReason("x")); err != nil || opts != 1 {
		t.Fatal(err, opts)
	}
	for _, tt := range []struct {
		message any
		want    string
	}{
		{created, `{"content":"\u003c@1\u003e hi","allowed_mentions":{"parse":null,"roles":null,"users":null,"replied_user":false},"flags":64}`},
		{edited, `{"content":"\u003c@1\u003e hi","allowed_mentions":{"parse":null,"roles":null,"users":null,"replied_user":false}}`},
	} {
		got, err := json.Marshal(tt.message)
		if err != nil || string(got) != tt.want {
			t.Errorf("%s, %v\nwant %s", got, err, tt.want)
		}
	}
}

func TestFailure(t *testing.T) {
	t.Parallel()
	gone := errors.New("unknown interaction")
	for _, err := range []error{
		Send(func(discord.MessageCreate, ...rest.RequestOpt) error { return gone }, Private("x"), "answer /tag"),
		Edit(func(discord.MessageUpdate, ...rest.RequestOpt) (*discord.Message, error) { return nil, gone }, Edited("x"), "answer /tag"),
	} {
		if !errors.Is(err, gone) || err.Error() != "answer /tag: unknown interaction" {
			t.Errorf("error %v", err)
		}
	}
}
