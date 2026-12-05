package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"operator/config"
	"operator/internal/benchmark"
	"operator/internal/evaluation"
	"operator/internal/inference"
	"operator/internal/persistence"
	"operator/internal/provider"
	"operator/internal/telemetry"
	"operator/internal/ui"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "operator:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) (err error) {
	bench := len(args) > 0 && args[0] == "benchmark"
	memoryBench := len(args) > 0 && args[0] == "benchmark-memory"
	if bench || memoryBench {
		args = args[1:]
	}
	fs := flag.NewFlagSet("operator", flag.ContinueOnError)
	path := fs.String("config", "", "YAML file (defaults to ./operator.yaml when present)")
	var dataset, sessionName string
	if bench {
		fs.StringVar(&dataset, "dataset", "", "labeled JSONL dataset")
	} else if !memoryBench {
		fs.StringVar(&sessionName, "session", "", "create or resume a named conversation")
	}
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: operator [-config file] [-session name]\n       operator benchmark -dataset file [-config file]\n       operator benchmark-memory [-config file]")
		fs.PrintDefaults()
	}
	if err = fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	var c config.Config
	if *path == "" {
		c, err = config.LoadProject(".")
	} else {
		c, err = config.Load(*path)
	}
	if err != nil {
		return err
	}
	var rows []benchmark.Row
	if bench {
		if dataset == "" {
			return errors.New("benchmark requires -dataset")
		}
		f, e := os.Open(dataset)
		if e != nil {
			return e
		}
		rows, e = benchmark.Read(f)
		f.Close()
		if e != nil {
			return e
		}
	}
	logger, shutdown, err := telemetry.Setup(c)
	if err != nil {
		return err
	}
	defer func() {
		flush, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = errors.Join(err, shutdown(flush))
	}()
	logs := false
	for _, s := range c.Strategies {
		if (s.Name == "logprob" || s.Name == "entropy") && s.Weight > 0 {
			logs = true
		}
	}
	local := provider.NewOllama(c.Local, logs)
	e := &inference.Engine{Local: local, Cloud: provider.NewCloud(c.Cloud), Evaluator: evaluation.New(c.Strategies, provider.NewOllamaJudge(c.Local)), Config: c}
	if bench || memoryBench || c.Mode != "cloud" {
		fmt.Fprintln(os.Stderr, "Loading Ollama model", c.Local.Model)
		if err := local.Preload(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "Preload failed:", err)
			logger.Warn("Ollama preload failed")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if memoryBench {
		return benchmark.RunMemory(ctx, e, os.Stdout)
	}
	if bench {
		fmt.Printf("Routing benchmark · %d prompts · threshold %g\nLocal: %s · Cloud: %s\n\n", len(rows), c.Threshold, c.Local.Model, c.Cloud.Model)
		report, err := benchmark.Run(ctx, e, rows, os.Stdout)
		fmt.Println(report)
		if err == nil && (report.Stats.Failures > 0 || report.LocalFailures > 0) {
			return errors.New("benchmark encountered provider failures")
		}
		return err
	}
	db, err := persistence.Open(c.Database)
	if err != nil {
		return err
	}
	defer db.Close()
	session, cancel := context.WithCancel(ctx)
	defer cancel()
	model := ui.New(session, e, db, logger)
	if sessionName != "" {
		if err := model.OpenSession(sessionName); err != nil {
			return err
		}
	}
	if _, err = tea.NewProgram(model, tea.WithoutSignalHandler()).Run(); err != nil {
		return err
	}
	fmt.Println(model.Summary())
	return nil
}
