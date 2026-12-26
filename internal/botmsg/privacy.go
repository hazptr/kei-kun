package botmsg

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the module does with members' data: a message names who sent and who last edited it.
func Privacy() core.Privacy {
	return core.Privacy{Keeps: []core.Kept{{
		Tables: []string{"bot_messages"}, What: msgPrivacyMessagesWhat(), Why: msgPrivacyMessagesWhy(),
		Until: msgPrivacyMessagesUntil(), Staff: true,
	}}}
}
