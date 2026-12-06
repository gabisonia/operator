package maf_test

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"testing"
	"time"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/message"
	"github.com/microsoft/agent-framework-go/provider/openaiprovider"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

var model = flag.String("maf-model", "", "installed Ollama model for the live MAF session test")

func TestStructuredSession(t *testing.T) {
	if *model == "" {
		t.Skip("pass -maf-model to run against local Ollama")
	}
	client := openai.NewClient(option.WithBaseURL("http://127.0.0.1:11434/v1"), option.WithAPIKey("ollama"), option.WithMaxRetries(0))
	a := openaiprovider.NewChatCompletionsAgent(client, openaiprovider.AgentConfig{
		Config:       agent.Config{HistoryProvider: agent.NewInMemoryHistoryProvider(agent.InMemoryHistoryProviderConfig{})},
		ProviderName: "ollama",
		Model:        *model,
	})
	session := &agent.Session{}
	code := rand.Text()[:8]
	prompts := []string{
		fmt.Sprintf("The parcel code is %s. Copy it exactly into the code field.", code),
		"What was the parcel code from my previous message? Copy it exactly into the code field.",
	}
	for i, prompt := range prompts {
		var parcel struct {
			Code string `json:"code"`
		}
		msg := message.NewText(prompt)
		msg.Role = message.RoleUser
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		start := time.Now()
		_, err := a.Run(ctx, []*message.Message{msg}, agent.Stream(false), agent.WithSession(session), agent.WithStructuredOutput(&parcel)).Collect()
		cancel()
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		if parcel.Code != code {
			t.Fatalf("turn %d: decoded code %q, want %q", i+1, parcel.Code, code)
		}
		t.Logf("turn %d: %s returned code %q in %s", i+1, *model, parcel.Code, time.Since(start).Round(time.Millisecond))
	}
}
