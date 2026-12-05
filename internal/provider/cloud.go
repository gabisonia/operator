package provider

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/provider/openaiprovider"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"operator/config"
	"operator/internal/chat"
)

type Cloud struct {
	config     config.Cloud
	agent      *agent.Agent
	missingKey bool
}

func NewCloud(c config.Cloud) *Cloud {
	key := os.Getenv(c.KeyEnv)
	client := openai.NewClient(option.WithAPIKey(key), option.WithBaseURL(c.Endpoint), option.WithMaxRetries(0))
	return &Cloud{config: c, missingKey: c.KeyEnv != "" && key == "", agent: openaiprovider.NewChatCompletionsAgent(client, openaiprovider.AgentConfig{Model: c.Model})}
}

func (p *Cloud) Generate(ctx context.Context, msgs []chat.Message) (chat.Answer, error) {
	if p.missingKey {
		return chat.Answer{}, fmt.Errorf("set %s for cloud inference", p.config.KeyEnv)
	}
	ctx, cancel := context.WithTimeout(ctx, p.config.Timeout)
	defer cancel()
	r, err := run(ctx, p.agent, msgs)
	if err != nil {
		var apiErr *openai.Error
		if errors.As(err, &apiErr) {
			return chat.Answer{}, fmt.Errorf("cloud HTTP %d for model %s", apiErr.StatusCode, p.config.Model)
		}
		return chat.Answer{}, err
	}
	a := chat.Answer{Text: r.String(), Finish: r.FinishReason}
	if raw, ok := r.RawRepresentation.(*openai.ChatCompletion); ok {
		a.Model = raw.Model
		if raw.Usage.JSON.PromptTokens.Valid() {
			a.Usage.Input = &raw.Usage.PromptTokens
		}
		if raw.Usage.JSON.CompletionTokens.Valid() {
			a.Usage.Output = &raw.Usage.CompletionTokens
		}
		if a.Text == "" && len(raw.Choices) > 0 {
			a.Text = raw.Choices[0].Message.Refusal
		}
	}
	return a, nil
}
