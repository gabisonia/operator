package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/format"
	"github.com/microsoft/agent-framework-go/message"
	"github.com/microsoft/agent-framework-go/tool"

	"operator/config"
	"operator/internal/chat"
)

type Ollama struct {
	config   config.Local
	http     *http.Client
	agent    *agent.Agent
	logprobs bool
	judge    bool
}

func NewOllama(c config.Local, logprobs bool) *Ollama {
	p := &Ollama{config: c, http: &http.Client{Timeout: c.Timeout}, logprobs: logprobs}
	p.agent = agent.New(agent.ProviderConfig{ProviderName: "ollama", Run: p.invoke}, agent.Config{})
	return p
}

const reviewFormat = `{
 "type":"object",
 "properties":{
  "check":{"type":"string","minLength":1,"maxLength":180},
  "grounded":{"type":"boolean"},
  "verdict":{"type":"string","enum":["supported","incorrect","uncertain"]},
  "score":{"type":"number","minimum":0,"maximum":1}
 },
 "required":["check","grounded","verdict","score"],"additionalProperties":false
}`

// NewOllamaJudge requests reproducible JSON reviews without collecting token evidence for the review itself.
func NewOllamaJudge(c config.Local) *Ollama {
	p := &Ollama{config: c, http: &http.Client{Timeout: c.Timeout}, judge: true}
	p.agent = agent.New(agent.ProviderConfig{
		ProviderName: "ollama", Run: p.invoke,
		Format: func(any) (format.ResponseFormat, error) {
			return format.ResponseFormat{Kind: "json", Name: "review", Schema: json.RawMessage(reviewFormat)}, nil
		},
		Unmarshal: func(_ format.ResponseFormat, data []byte, dest any) error {
			// An incomplete assessment still carries measurable inference usage.
			// Leave the review empty for evaluation to reject as a whole.
			var decoded chat.Review
			if err := json.Unmarshal(data, &decoded); err == nil {
				*dest.(*chat.Review) = decoded
			}
			return nil
		},
	}, agent.Config{})
	return p
}

type wireFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  any             `json:"parameters,omitempty"`
	Arguments   json.RawMessage `json:"arguments,omitempty"`
}
type wireTool struct {
	Type     string       `json:"type,omitempty"`
	Function wireFunction `json:"function"`
}
type ollamaRequest struct {
	Tools     []wireTool      `json:"tools,omitempty"`
	Format    json.RawMessage `json:"format,omitempty"`
	Options   map[string]int  `json:"options,omitempty"`
	Model     string          `json:"model"`
	KeepAlive any             `json:"keep_alive"`
	Messages  []chat.Message  `json:"messages,omitempty"`
	Stream    bool            `json:"stream"`
	Logprobs  bool            `json:"logprobs,omitempty"`
	Top       int             `json:"top_logprobs,omitempty"`
}

type ollamaResponse struct {
	Model   string
	Message struct {
		Content string
		Calls   []wireTool `json:"tool_calls"`
	}
	Done     bool
	Error    string
	Finish   string        `json:"done_reason"`
	Input    *int64        `json:"prompt_eval_count"`
	Output   *int64        `json:"eval_count"`
	Duration time.Duration `json:"eval_duration"`
	Tokens   []chat.Token  `json:"logprobs"`
}

func (p *Ollama) request() ollamaRequest {
	var keep any = p.config.KeepAlive
	if keep == "-1" {
		keep = -1
	}
	return ollamaRequest{Model: p.config.Model, KeepAlive: keep}
}

var errTools = errors.New("model does not support tools")

var errLogprobs = errors.New("Ollama declined token log probabilities")

func (p *Ollama) post(ctx context.Context, path string, input ollamaRequest) (ollamaResponse, error) {
	var out ollamaResponse
	data, err := json.Marshal(input)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(p.config.Endpoint, "/")+path, bytes.NewReader(data))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.http.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		if len(input.Tools) > 0 && res.StatusCode == 400 && strings.Contains(strings.ToLower(string(body)), "does not support tools") {
			return out, errTools
		}
		if input.Logprobs && (res.StatusCode == 400 || res.StatusCode == 422 || res.StatusCode == 501) && strings.Contains(strings.ToLower(string(body)), "logprob") {
			return out, errLogprobs
		}
		return out, fmt.Errorf("Ollama HTTP %d for model %s", res.StatusCode, p.config.Model)
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&out); err != nil {
		return out, fmt.Errorf("decode Ollama response: %w", err)
	}
	if out.Error != "" || !out.Done {
		return out, errors.New("Ollama did not complete the request")
	}
	return out, nil
}

// InstalledModels lists model IDs on the configured Ollama server.
func InstalledModels(ctx context.Context, c config.Local) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Endpoint, "/")+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Ollama model list returned HTTP %d", resp.StatusCode)
	}
	var list struct{ Models []struct{ Name string } }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range list.Models {
		if m.Name != "" {
			ids = append(ids, m.Name)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (p *Ollama) Preload(ctx context.Context) error {
	_, err := p.post(ctx, "/api/generate", p.request())
	return err
}

func (p *Ollama) invoke(ctx context.Context, msgs []*message.Message, opts ...agent.Option) iter.Seq2[*agent.ResponseUpdate, error] {
	return func(yield func(*agent.ResponseUpdate, error) bool) {
		req := p.request()
		for t := range agent.AllOptions(opts, agent.WithTool) {
			if schema, ok := t.(tool.SchemaTool); ok {
				req.Tools = append(req.Tools, wireTool{Type: "function", Function: wireFunction{Name: t.Name(), Description: t.Description(), Parameters: schema.Schema()}})
			}
		}
		if p.judge {
			f, ok := agent.GetOption(opts, agent.WithResponseFormat)
			if !ok {
				yield(nil, errors.New("missing judge response format"))
				return
			}
			req.Format = f.Schema.(json.RawMessage)
			req.Options = map[string]int{"temperature": 0, "num_predict": 192}
		}
		for _, m := range msgs {
			req.Messages = append(req.Messages, chat.Message{Role: string(m.Role), Content: m.String()})
		}
		if p.logprobs {
			req.Logprobs = true
			req.Top = 5
		}
		out, err := p.post(ctx, "/api/chat", req)
		if errors.Is(err, errLogprobs) {
			req.Logprobs = false
			req.Top = 0
			out, err = p.post(ctx, "/api/chat", req)
		}
		if err != nil {
			yield(nil, err)
			return
		}
		yield(&agent.ResponseUpdate{Role: message.RoleAssistant, Contents: message.Contents{&message.TextContent{Text: out.Message.Content}}, FinishReason: out.Finish, RawRepresentation: &out}, nil)
	}
}

func (p *Ollama) Generate(ctx context.Context, msgs []chat.Message) (chat.Answer, error) {
	return p.GenerateWithTool(ctx, msgs, nil)
}

func (p *Ollama) GenerateWithTool(ctx context.Context, msgs []chat.Message, schema tool.SchemaTool) (chat.Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, p.config.Timeout)
	defer cancel()
	var review *chat.Review
	var opts []agent.Option
	if p.judge {
		review = new(chat.Review)
		opts = append(opts, agent.WithStructuredOutput(review))
	}
	r, err := run(ctx, p.agent, msgs, schema, opts...)
	unavailable := errors.Is(err, errTools)
	if unavailable {
		r, err = run(ctx, p.agent, msgs, nil, opts...)
	}
	if err != nil {
		return chat.Answer{}, err
	}
	raw, ok := r.RawRepresentation.(*ollamaResponse)
	if !ok {
		return chat.Answer{}, errors.New("missing Ollama response")
	}
	var calls []chat.ToolCall
	for _, c := range raw.Message.Calls {
		calls = append(calls, chat.ToolCall{Name: c.Function.Name, Arguments: string(c.Function.Arguments)})
	}
	return chat.Answer{Review: review, ToolCalls: calls, ToolsUnavailable: unavailable, Text: r.String(), Model: raw.Model, Finish: r.FinishReason, Tokens: raw.Tokens, Usage: chat.Usage{Input: raw.Input, Output: raw.Output, Generation: raw.Duration}}, nil
}
