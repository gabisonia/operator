package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/microsoft/agent-framework-go/embedding"
	"github.com/microsoft/agent-framework-go/provider/openaiprovider"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"operator/config"
)

// LocalEmbeddings sends only to the configured Ollama endpoint. The client uses
// an Ollama placeholder credential, independent of the cloud configuration.
type LocalEmbeddings struct {
	model     string
	generator embedding.Generator[string, *embedding.Of[float32]]
}

func NewLocalEmbeddings(c config.Config) *LocalEmbeddings {
	client := openai.NewClient(option.WithBaseURL(strings.TrimRight(c.Local.Endpoint, "/")+"/v1"), option.WithAPIKey("ollama"), option.WithMaxRetries(0), option.WithRequestTimeout(c.Local.Timeout))
	return &LocalEmbeddings{c.Memory.EmbeddingModel, openaiprovider.NewEmbeddingGenerator(client, openaiprovider.EmbeddingGeneratorConfig{Model: c.Memory.EmbeddingModel})}
}

func (e *LocalEmbeddings) Embed(ctx context.Context, texts []string, query bool) ([][]float32, error) {
	inputs := texts
	if strings.SplitN(e.model, ":", 2)[0] == "nomic-embed-text" {
		prefix := "search_document: "
		if query {
			prefix = "search_query: "
		}
		inputs = make([]string, len(texts))
		for i, text := range texts {
			inputs[i] = prefix + text
		}
	}
	batch, err := e.generator.Generate(ctx, inputs, &embedding.Options{RawRepresentationFactory: func(any) any {
		return openai.EmbeddingNewParams{EncodingFormat: openai.EmbeddingNewParamsEncodingFormatFloat}
	}})
	if err != nil {
		return nil, fmt.Errorf("local embedding model %q: %w", e.model, err)
	}
	vectors := make([][]float32, len(batch.Embeddings))
	for i, item := range batch.Embeddings {
		vectors[i] = item.Vector
	}
	return vectors, nil
}
