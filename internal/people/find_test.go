package people_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// found is Discord's answers to Find: member and user, or their errors.
type found struct {
	member    *discord.Member
	memberErr error
	user      *discord.User
	userErr   error
}

func (f found) GetMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) (*discord.Member, error) {
	return f.member, f.memberErr
}

func (f found) GetUser(snowflake.ID, ...rest.RequestOpt) (*discord.User, error) {
	return f.user, f.userErr
}

func TestFind(t *testing.T) {
	t.Parallel()
	down := errors.New("connection reset")
	unknownMember := error(&rest.Error{
		Response: &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found"},
		Code:     rest.JSONErrorCodeUnknownMember, Message: "Unknown Member",
	})
	bot := discord.User{ID: 7, Username: "bot", Bot: true}
	for _, tt := range []struct {
		name     string
		from     found
		user     discord.User
		inServer bool
		want     error
	}{
		{"in the server", found{member: &discord.Member{User: bot}}, bot, true, nil},
		{"left", found{memberErr: unknownMember, user: &bot}, bot, false, nil},
		{"no such user", found{memberErr: unknownMember, userErr: unknownUser()}, discord.User{}, false, people.ErrNoUser},
		{"no such user, by the member", found{memberErr: unknownUser()}, discord.User{}, false, people.ErrNoUser},
		{"no answer on the member", found{memberErr: down, user: &bot}, discord.User{}, false, down},
		{"no answer on the user", found{memberErr: unknownMember, userErr: down}, discord.User{}, false, down},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u, m, err := people.Find(t.Context(), tt.from, guild, 7)
			if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if u.ID != tt.user.ID || u.Bot != tt.user.Bot || (m != nil) != tt.inServer {
				t.Errorf("Find = %+v, %+v; want %+v, in the server %v", u, m, tt.user, tt.inServer)
			}
		})
	}
}
