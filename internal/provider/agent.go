// Package provider adapts Operator conversations to Microsoft Agent Framework agents.
package provider

import (
	"context"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/message"
	"github.com/microsoft/agent-framework-go/tool"

	"operator/internal/chat"
)

func run(ctx context.Context, a *agent.Agent, transcript []chat.Message, schema tool.SchemaTool, extra ...agent.Option) (*agent.Response, error) {
	messages := make([]*message.Message, 0, len(transcript))
	for _, m := range transcript {
		messages = append(messages, m.FrameworkMessage())
	}
	opts := append([]agent.Option{agent.Stream(false)}, extra...)
	if schema != nil {
		// A schema-only declaration returns tool calls to the orchestrator.
		opts = append(opts, agent.WithTool(struct{ tool.SchemaTool }{schema}))
	}
	return a.Run(ctx, messages, opts...).Collect()
}
