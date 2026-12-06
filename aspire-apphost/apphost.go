// The Go AppHost owns the local inference service and both Operator entry points.
package main

import (
	"log"
	"path/filepath"

	"apphost/modules/aspire"
	"operator/config"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(aspire.FormatError(err))
	}
}

func run() error {
	builder, err := aspire.CreateBuilder()
	if err != nil {
		return err
	}
	dir, err := builder.AppHostDirectory()
	if err != nil {
		return err
	}
	root := filepath.Dir(dir)
	c, err := config.LoadProject(root)
	if err != nil {
		return err
	}

	var model aspire.OllamaModelResource
	var embeddings aspire.OllamaModelResource
	var endpoint aspire.EndpointReference
	if c.Local.Hosting == "native" {
		ollama := builder.AddOllamaLocal("ollama")
		model = ollama.AddNamedModel("local-model", c.Local.Model)
		if c.Memory.Search == "hybrid" {
			embeddings = ollama.AddNamedModel("memory-embeddings", c.Memory.EmbeddingModel)
		}
		endpoint = ollama.GetEndpoint("http")
	} else {
		ollama := builder.AddOllama("ollama").WithDataVolume(aspire.DataVolumeName("operator-ollama-models"))
		model = ollama.AddNamedModel("local-model", c.Local.Model)
		if c.Memory.Search == "hybrid" {
			embeddings = ollama.AddNamedModel("memory-embeddings", c.Memory.EmbeddingModel)
		}
		endpoint = ollama.GetEndpoint("http")
	}
	cloud := builder.AddExternalService("cloud", c.Cloud.Endpoint)
	var key aspire.ParameterResource
	if c.Cloud.KeyEnv != "" {
		configured, err := builder.GetConfiguration().Exists(c.Cloud.KeyEnv)
		if err != nil {
			return err
		}
		if configured {
			key = builder.AddParameterFromConfiguration("cloud-api-key", c.Cloud.KeyEnv, aspire.AddParameterFromConfigurationSecret(true))
		}
	}
	addOperator := func(name string) aspire.GoAppResource {
		app := builder.AddGoApp(name, root, aspire.AddGoAppPackagePath("./cmd/operator")).
			WithEnvironment("OPERATOR_OLLAMA_ENDPOINT", endpoint).
			WithEnvironment("OPERATOR_CLOUD_ENDPOINT", cloud).
			WithOtlpExporter(aspire.OtlpExporterProtocol(aspire.OtlpProtocolGrpc)).
			WaitFor(model)
		if embeddings != nil {
			app.WaitFor(embeddings)
		}
		if key != nil {
			app.WithEnvironment(c.Cloud.KeyEnv, key)
		}
		return app
	}
	addOperator("operator").WithTerminal().WithExplicitStart()
	addOperator("benchmark").WithAppArgs([]any{"benchmark", "-dataset", "examples/routing.jsonl"}).WithExplicitStart()

	app, err := builder.Build()
	if err != nil {
		return err
	}
	return app.Run()
}
