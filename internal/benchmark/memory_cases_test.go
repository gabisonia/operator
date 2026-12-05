package benchmark

import (
	"context"
	"strings"
	"testing"

	"github.com/microsoft/agent-framework-go/tool"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
	"operator/internal/inference"
)

func TestMemoryScoring(t *testing.T) {
	cases := make(map[string]memoryCase)
	for _, c := range memoryCases {
		cases[c.name] = c
	}
	for _, test := range []struct {
		name, answer      string
		found             []int64
		content, citation bool
	}{
		{"revised allowance", "92 [turn 7]", []int64{7, 6}, true, true},
		{"revised allowance", "92 credits [turn 6]", []int64{7, 6}, true, false},
		{"revised allowance", "92 credits [turn 7]", []int64{6}, true, false},
		{"revised allowance", "37 credits [turn 7]", []int64{7, 6}, false, true},
		{"revised allowance", "92 credits or 37 credits [turn 7]", []int64{7, 6}, false, true},
		{"revised allowance", "92 goats [turn 7]", []int64{7}, false, true},
		{"reassigned inspection", "Rowan Pike [turn 5] [turn 4]", []int64{5, 4}, true, false},
		{"launch / paraphrase", "The supplier missed its shipment. [turn 2]", []int64{2}, true, true},
		{"missing detail / related turn", "UNKNOWN", []int64{8}, true, false},
		{"missing detail / related turn", "Blue [turn 8]", []int64{8}, false, false},
	} {
		t.Run(test.name+"/"+test.answer, func(t *testing.T) {
			row := cases[test.name]
			res := inference.Result{Answer: test.answer, Record: inference.Record{Selected: "local", Tool: &inference.ToolUse{Status: "searched", TurnIDs: test.found}}}
			if got := row.answerOK(res); got != test.content {
				t.Errorf("content: got %t, want %t", got, test.content)
			}
			if got := row.citationOK(res); got != test.citation {
				t.Errorf("citation: got %t, want %t", got, test.citation)
			}
		})
	}
}

type memoryBenchmarkModel struct{}

func (memoryBenchmarkModel) Generate(_ context.Context, messages []chat.Message) (chat.Answer, error) {
	last := messages[len(messages)-1].Content
	answer := "UNKNOWN"
	if strings.Contains(last, "six times seven") {
		answer = "42"
	}
	if strings.Contains(last, "missed its shipment") {
		answer = "The supplier missed its shipment. [turn 2]"
	}
	return chat.Answer{Text: answer}, nil
}

func (m memoryBenchmarkModel) GenerateWithTool(ctx context.Context, msgs []chat.Message, _ tool.SchemaTool) (chat.Answer, error) {
	if strings.Contains(msgs[len(msgs)-1].Content, "six times seven") {
		return m.Generate(ctx, msgs)
	}
	return chat.Answer{ToolCalls: []chat.ToolCall{{Name: "search_memory", Arguments: `{"query":"launch"}`}}}, nil
}

func TestPairedMemoryBenchmark(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	e := inference.Engine{Config: cfg, Local: memoryBenchmarkModel{}, Evaluator: evaluation.New([]config.Strategy{{Name: "validation", Weight: 1}}, nil)}
	var out strings.Builder
	if err := RunMemory(t.Context(), &e, &out); err != nil {
		t.Fatal(err)
	}
	// The fixed query retrieves the launch for both wordings, and irrelevant
	// evidence for the missing facts. Baseline answers never see the source.
	for _, want := range []string{"Tool choices 9/9", "source hits@3 2/6", "supported citations 2/6", "Answers · baseline 3/9 · enabled 3/9", "latest decisions 0/2", "abstentions 0/2", `keywords "launch" · IDs [2]`, "Mean paired latency delta"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in report:\n%s", want, out.String())
		}
	}
}
