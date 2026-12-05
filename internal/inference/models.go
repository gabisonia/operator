package inference

import (
	"context"

	"operator/config"
	"operator/internal/evaluation"
	"operator/internal/provider"
)

// NewLocalPipeline builds the generator and its judge from the same Ollama model.
func NewLocalPipeline(c config.Config) (*provider.Ollama, evaluation.Pipeline) {
	logs := false
	for _, s := range c.Strategies {
		if (s.Name == "logprob" || s.Name == "entropy") && s.Weight > 0 {
			logs = true
		}
	}
	return provider.NewOllama(c.Local, logs), evaluation.New(c.Strategies, provider.NewOllamaJudge(c.Local))
}

// WithLocalModel prepares a replacement without changing the current engine
// while Ollama is loading the weights.
func (e *Engine) WithLocalModel(ctx context.Context, id string) (*Engine, error) {
	next := *e
	next.Config.Local.Model = id
	local, evaluator := NewLocalPipeline(next.Config)
	if err := local.Preload(ctx); err != nil {
		return nil, err
	}
	next.Local, next.Evaluator = local, evaluator
	return &next, nil
}

func (e *Engine) WithCloudModel(id string) *Engine {
	next := *e
	next.Config.Cloud.Model = id
	next.Cloud = provider.NewCloud(next.Config.Cloud)
	return &next
}
