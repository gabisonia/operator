// Package provider adapts Operator conversations to Microsoft Agent Framework agents.
package provider

import (
	"context"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/message"

	"operator/internal/chat"
)

func run(ctx context.Context, a *agent.Agent, transcript []chat.Message) (*agent.Response, error) {
	messages := make([]*message.Message, 0, len(transcript))
	for _, m := range transcript {
		msg := message.NewText(m.Content)
		msg.Role = message.Role(m.Role)
		messages = append(messages, msg)
	}
	return a.Run(ctx, messages, agent.Stream(false)).Collect()
}
