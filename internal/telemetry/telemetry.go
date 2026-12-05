package telemetry

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"

	"operator/config"
)

func Setup(c config.Config) (*slog.Logger, func(context.Context) error, error) {
	var files []*os.File
	var tp *trace.TracerProvider
	closeAll := func(ctx context.Context) error {
		var err error
		if tp != nil {
			err = tp.Shutdown(ctx)
		}
		for _, f := range files {
			err = errors.Join(err, f.Close())
		}
		return err
	}
	open := func(path string) (*os.File, error) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			files = append(files, f)
		}
		return f, err
	}
	var out io.Writer = io.Discard
	if c.Logging.File != "" {
		f, err := open(c.Logging.File)
		if err != nil {
			return nil, nil, err
		}
		out = f
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(c.Logging.Level)); err != nil {
		closeAll(context.Background())
		return nil, nil, err
	}
	logger := slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: lvl}))
	var opts []trace.TracerProviderOption
	if c.Telemetry.TraceFile != "" {
		f, err := open(c.Telemetry.TraceFile)
		if err != nil {
			closeAll(context.Background())
			return nil, nil, err
		}
		exp, err := stdouttrace.New(stdouttrace.WithWriter(f))
		if err != nil {
			closeAll(context.Background())
			return nil, nil, err
		}
		opts = append(opts, trace.WithBatcher(exp))
	}
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" {
		exp, err := otlptracegrpc.New(context.Background())
		if err != nil {
			closeAll(context.Background())
			return nil, nil, err
		}
		opts = append(opts, trace.WithBatcher(exp))
	}
	if len(opts) > 0 {
		res, err := resource.New(context.Background(), resource.WithAttributes(attribute.String("service.name", "operator")), resource.WithFromEnv())
		if err != nil {
			closeAll(context.Background())
			return nil, nil, err
		}
		tp = trace.NewTracerProvider(append(opts, trace.WithResource(res))...)
		otel.SetTracerProvider(tp)
	}
	return logger, closeAll, nil
}
