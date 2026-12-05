package ui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"operator/internal/inference"
	"operator/internal/provider"
)

type modelCommandDone struct {
	ctx     context.Context
	engine  *inference.Engine
	mode    string
	message string
}

func modeMarkers(mode, active, startup string) string {
	var labels []string
	if mode == startup {
		labels = append(labels, "default")
	}
	if mode == active {
		labels = append(labels, "active")
	}
	if len(labels) == 0 {
		return ""
	}
	return " (" + strings.Join(labels, ", ") + ")"
}

func (m *Model) selectAuto() tea.Cmd {
	m.mode = "auto"
	return printLine("Mode auto · " + m.engine.Config.Local.Model + " → " + m.engine.Config.Cloud.Model)
}

func (m *Model) modelCommand(args []string) tea.Cmd {
	command := args[0]
	mode := strings.TrimPrefix(command, "/")
	if command == "/models" && len(args) != 1 {
		if len(args) == 2 && args[1] == "auto" {
			return m.selectAuto()
		}
		return printLine("Usage: /models [auto]")
	}
	if len(args) > 2 {
		return printLine("Usage: " + command + " [MODEL]")
	}
	current := m.engine
	if command != "/models" && len(args) == 1 {
		m.mode = mode
		id := current.Config.Local.Model
		if mode == "cloud" {
			id = current.Config.Cloud.Model
		}
		return printLine("Mode " + mode + " · " + id)
	}
	if command == "/cloud" {
		m.engine = current.WithCloudModel(args[1])
		m.mode = mode
		return printLine("Mode cloud · " + args[1])
	}

	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	if command == "/models" {
		m.activity = "Listing installed Ollama models…"
		cfg, active, threshold := current.Config, m.mode, m.threshold
		return func() tea.Msg {
			text := fmt.Sprintf("Auto%s · /models auto\n  Try %s first. Use %s if local inference fails, the answer fails review, or the routing score is missing or below %g.\nLocal%s · /local [MODEL]\n  %s · %s\nCloud%s · /cloud [MODEL]\n  %s · %s\nInstalled on Ollama",
				modeMarkers("auto", active, cfg.Mode), cfg.Local.Model, cfg.Cloud.Model, threshold,
				modeMarkers("local", active, cfg.Mode), cfg.Local.Model, cfg.Local.Endpoint,
				modeMarkers("cloud", active, cfg.Mode), cfg.Cloud.Model, cfg.Cloud.Endpoint)
			ids, err := provider.InstalledModels(ctx, cfg.Local)
			switch {
			case err != nil:
				text += "\n  List unavailable: " + err.Error()
			case len(ids) == 0:
				text += "\n  (none)"
			default:
				text += "\n  " + strings.Join(ids, "\n  ")
			}
			return modelCommandDone{ctx: ctx, message: text}
		}
	}

	id := args[1]
	m.activity = "Loading " + id + " in Ollama…"
	return func() tea.Msg {
		next, err := current.WithLocalModel(ctx, id)
		if err != nil {
			return modelCommandDone{ctx: ctx, message: fmt.Sprintf("Could not select %s: %v. Use /models to see installed models.", id, err)}
		}
		return modelCommandDone{ctx: ctx, engine: next, mode: mode, message: "Mode local · " + id}
	}
}

func (m *Model) finishModelCommand(done modelCommandDone) tea.Cmd {
	err := done.ctx.Err()
	m.cancel()
	m.cancel = nil
	if m.leaving {
		return tea.Quit
	}
	if err != nil {
		return printLine("Model command canceled.")
	}
	if done.engine != nil {
		m.engine = done.engine
		m.mode = done.mode
	}
	return printLine(done.message)
}
