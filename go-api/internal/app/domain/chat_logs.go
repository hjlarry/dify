package domain

import identity "github.com/langgenius/dify/go-api/internal/identity/domain"

var ErrChatLog = identity.Reject(404, "conversation_not_found", "The conversation was not found for this user and app.")

type ChatLogFilter struct {
	Mode, Keyword                 string
	Page, Limit                   int
	Users, Accounts               []string
	Created, Ascending, Annotated bool
	Dates                         StatisticRange
}

func ChatMode(mode string) bool {
	return mode == "chat" || mode == "agent-chat" || mode == "advanced-chat" || mode == "agent"
}
