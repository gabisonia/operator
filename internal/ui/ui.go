// Package ui presents committed turns in the terminal's normal scrollback.
package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/microsoft/agent-framework-go/tool"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/inference"
	"operator/internal/memory"
)

var (
	heading    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	divider    = lipgloss.NewStyle().Faint(true)
	localLabel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("2"))
	cloudLabel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("5"))
)

const help = `/local [MODEL]           Use Ollama; optionally select and load a local model
/cloud [MODEL]           Use the cloud; optionally select a cloud model
/auto                    Route between the currently selected models
/threshold [0..1]        Show or change the routing threshold
/models                  Show selections, endpoints and installed Ollama models
/stats                   Show session totals
/history                 Show active conversation and recent routing history
/session [NAME|-]        Create or resume a named chat; - starts a temporary chat
/sessions  /context      List saved chats or inspect active context
/recall TEXT             Search older turns in the active named chat
/note [TEXT|-]           View, replace or clear the pinned session note
/clear                   Clear conversation context and terminal view
/debug                   Toggle detailed evaluation metadata
/help  /exit             Show commands or end session`

type Repository interface {
	memory.Reader
	Save(context.Context, inference.Record) error
	Recent(context.Context, int) ([]inference.Record, error)
	OpenSession(context.Context, string, int) (chat.Session, error)
	SaveSessionTurn(context.Context, chat.Session, chat.Turn) error
	ClearSession(context.Context, chat.Session) error
	SetSessionNote(context.Context, chat.Session, string) error
	Recall(context.Context, string, string) ([]chat.Turn, error)
	Sessions(context.Context) ([]string, error)
}

type Model struct {
	ctx            context.Context
	engine         *inference.Engine
	repo           Repository
	logger         *slog.Logger
	history        *chat.History
	session        chat.Session
	lastContext    string
	input          textinput.Model
	width          int
	mode           string
	threshold      float64
	debug, leaving bool
	cancel         context.CancelFunc
	activity       string
	stats          inference.Stats
}

type finished struct {
	query   string
	result  inference.Result
	saveErr error
}

type shutdown struct{}

func New(ctx context.Context, e *inference.Engine, repo Repository, log *slog.Logger) *Model {
	input := textinput.New()
	input.Prompt = "› "
	input.Placeholder = "Ask a question or type /help"
	input.Focus()
	return &Model{ctx: ctx, engine: e, repo: repo, logger: log, history: chat.NewHistory(e.Config.HistoryTurns), input: input, width: 72, mode: e.Config.Mode, threshold: e.Config.Threshold}
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, func() tea.Msg { <-m.ctx.Done(); return shutdown{} })
}

func (m *Model) Summary() string { return m.stats.String() }

func (m *Model) View() string {
	if m.leaving {
		return ""
	}
	title := heading.Render("Operator") + "  " + m.mode + "  ·  threshold " + strconv.FormatFloat(m.threshold, 'f', -1, 64)
	if m.session.Name != "" {
		title += "  ·  " + m.session.Name
	}
	if m.cancel != nil {
		return title + "\n" + clean(m.activity) + "  Ctrl+C to cancel\n"
	}
	return title + "\n" + m.input.View() + "\n"
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

func printLine(s string) tea.Cmd { return tea.Println(clean(s)) }

func questionLine(question string, width int) string {
	rule := strings.Repeat("-", max(1, min(72, width-1)))
	return divider.Render(rule) + "\n" + heading.Render("You ›") + " " + clean(question)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch ev := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = ev.Width
		m.input.Width = max(8, ev.Width-4)
	case shutdown:
		m.leaving = true
		if m.cancel != nil {
			m.cancel()
			return m, nil
		}
		return m, tea.Quit
	case modelCommandDone:
		return m, m.finishModelCommand(ev)
	case finished:
		m.cancel()
		m.cancel = nil
		r := ev.result.Record
		m.stats.Add(r)
		if r.Tool != nil && r.Tool.PromptBytes > 0 {
			m.lastContext += fmt.Sprintf("\nAfter memory lookup: %d message-content bytes including turn IDs %v.", r.Tool.PromptBytes, r.Tool.TurnIDs)
		}
		var memoryErr error
		if r.Selected != "" {
			memoryErr = m.commitAnswer(ev.query, ev.result.Answer)
		}
		m.logger.Info("turn completed", "mode", r.Mode, "route", r.Route, "selected", r.Selected, "duration", r.Total, "failed", r.Error != "")
		text := format(ev.result, m.debug)
		if memoryErr != nil {
			text += "\nConversation update failed: " + clean(memoryErr.Error())
		}
		if ev.saveErr != nil {
			text += "\nCould not save inference history: " + clean(ev.saveErr.Error())
		}
		if m.leaving {
			return m, tea.Sequence(tea.Println(text), tea.Quit)
		}
		return m, tea.Println(text)
	case tea.KeyMsg:
		if ev.Type == tea.KeyCtrlC {
			if m.cancel != nil {
				m.cancel()
				return m, nil
			}
			m.leaving = true
			return m, tea.Quit
		}
		if m.cancel != nil {
			return m, nil
		}
		if ev.Type == tea.KeyEnter {
			line := strings.TrimSpace(m.input.Value())
			m.input.Reset()
			if line == "" {
				return m, nil
			}
			if strings.HasPrefix(line, "/") {
				return m, m.command(line)
			}
			if m.session.Name != "" {
				if err := m.OpenSession(m.session.Name); err != nil {
					return m, printLine(err.Error())
				}
			}
			msgs, usage, err := m.history.Prompt(line, m.session.Note, m.engine.Config.ContextBytes)
			if err != nil {
				return m, printLine(err.Error())
			}
			m.lastContext = fmt.Sprintf("Last request used %d message-content bytes and %d recent turns.", usage.Bytes, usage.RecentTurns)
			if s := usage.Summary; s.Turns > 0 {
				m.lastContext += fmt.Sprintf("\nRolling summary from %d older turns (%d bytes sent):\n%s", s.Turns, len(s.Text), s.Text)
			} else {
				m.lastContext += "\nNo summary sent on this request."
			}
			ctx, cancel := context.WithCancel(m.ctx)
			m.cancel = cancel
			m.activity = "Working…"
			mode, t := m.mode, m.threshold
			var search tool.FuncTool
			if m.session.Name != "" && len(m.history.Messages()) > 0 {
				search = memory.New(m.repo, m.session.Name, m.session.Version)
			}
			return m, tea.Batch(tea.Println(questionLine(line, m.width)), func() tea.Msg {
				res := m.engine.RunWithMemory(ctx, msgs, mode, t, search)
				return finished{line, res, m.repo.Save(context.Background(), res.Record)}
			})
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *Model) command(line string) tea.Cmd {
	args := strings.Fields(line)
	switch args[0] {
	case "/local", "/cloud", "/models":
		return m.modelCommand(args)
	case "/session", "/sessions", "/context", "/note", "/recall":
		return m.contextCommand(args[0], strings.TrimSpace(strings.TrimPrefix(line, args[0])))
	}
	if len(args) > 1 && args[0] != "/threshold" {
		return printLine("Unexpected argument. Type /help for command usage.")
	}
	switch args[0] {
	case "/help":
		return printLine(help)
	case "/stats":
		return printLine(m.Summary())
	case "/auto":
		m.mode = "auto"
		return printLine("Mode auto · " + m.engine.Config.Local.Model + " → " + m.engine.Config.Cloud.Model)
	case "/threshold":
		if len(args) > 1 {
			v, err := strconv.ParseFloat(args[1], 64)
			if len(args) != 2 || err != nil || !config.Unit(v) {
				return printLine("Usage: /threshold [0..1]")
			}
			m.threshold = v
		}
		return printLine(fmt.Sprintf("Threshold %g", m.threshold))
	case "/debug":
		m.debug = !m.debug
		return printLine(fmt.Sprintf("Detailed metrics %t", m.debug))
	case "/clear":
		if err := m.clearContext(); err != nil {
			return printLine(err.Error())
		}
		return tea.Sequence(tea.ClearScreen, printLine("Conversation cleared."))
	case "/history":
		var b strings.Builder
		b.WriteString("Conversation\n")
		msgs := m.history.Messages()
		if len(msgs) == 0 {
			b.WriteString("(empty)\n")
		}
		for _, v := range msgs {
			fmt.Fprintf(&b, "%s › %s\n", v.Role, v.Content)
		}
		b.WriteString("\nRecent requests (newest first)")
		rows, err := m.repo.Recent(m.ctx, 20)
		if err != nil {
			fmt.Fprintf(&b, "\nHistory unavailable: %v", err)
		} else if len(rows) == 0 {
			b.WriteString("\n(empty)")
		}
		for _, r := range rows {
			fmt.Fprintf(&b, "\n%s  %s  %s  %s", r.At.Local().Format("2006-01-02 15:04:05"), r.Route, r.Total, r.Reason)
			if r.Error != "" {
				fmt.Fprintf(&b, "  error: %s", r.Error)
			}
		}
		return printLine(b.String())
	case "/exit":
		m.leaving = true
		return tea.Quit
	default:
		return printLine("Unknown command. Type /help.")
	}
}

func format(res inference.Result, debug bool) string {
	r := res.Record
	var b strings.Builder
	style := heading
	switch r.Selected {
	case "local":
		style = localLabel
	case "cloud":
		style = cloudLabel
	}
	fmt.Fprintf(&b, "%s\nTotal response time  %s\n\n", style.Render(clean(r.AnswerSource())), inference.Elapsed(r.Total))
	if r.Selected != "" {
		b.WriteString(clean(res.Answer))
	} else {
		fmt.Fprintf(&b, "Request failed: %s", clean(r.Error))
	}
	fmt.Fprintf(&b, "\n\n%s\n  Decision      %s (%s mode)\n  Reason        %s", heading.Render("Routing"), clean(r.Route), clean(r.Mode), clean(r.Reason))
	if e := r.Evaluation; e != nil {
		if e.Score != nil {
			fmt.Fprintf(&b, "\n  Local score   %.3f / threshold %g", *e.Score, r.Threshold)
		} else {
			b.WriteString("\n  Local score   unavailable")
		}
		var names []string
		for _, s := range e.Signals {
			name := s.Name
			if s.Value == nil {
				name += " (unavailable)"
			}
			names = append(names, name)
		}
		fmt.Fprintf(&b, "\n  Strategies    %s", clean(strings.Join(names, " + ")))
	}
	fmt.Fprintf(&b, "\n\n%s", heading.Render("Execution"))
	if t := r.Tool; t != nil {
		fmt.Fprintf(&b, "\n  %s    %s", t.Name, t.Status)
		if t.Status == "searched" || t.Status == "failed" {
			fmt.Fprintf(&b, " · lookup %s · turn IDs %v", inference.Elapsed(t.Lookup), t.TurnIDs)
		}
		if t.Request != nil {
			writeCall(&b, "Tool request", t.Request)
		}
	}
	if r.Local != nil {
		writeCall(&b, "Local inference", r.Local)
	}
	if r.Evaluation != nil {
		fmt.Fprintf(&b, "\n  %-16s%s", "Evaluation", inference.Elapsed(r.EvaluationTime))
		for _, signal := range r.Evaluation.Signals {
			if signal.Usage != nil {
				fmt.Fprintf(&b, "\n    Local judge%s", usage(*signal.Usage))
			}
		}
	}
	if r.Cloud != nil {
		writeCall(&b, "Cloud inference", r.Cloud)
	}
	if r.Cost != nil {
		fmt.Fprintf(&b, "\n  Est. cloud cost $%.6f", *r.Cost)
	} else if r.Cloud != nil {
		b.WriteString("\n  Est. cloud cost unavailable")
	}
	if debug {
		data, _ := json.MarshalIndent(r, "", "  ")
		fmt.Fprintf(&b, "\n%s", data)
	}
	return b.String()
}

func writeCall(b *strings.Builder, label string, c *inference.Call) {
	fmt.Fprintf(b, "\n  %-16s%s\n    %s%s", label, inference.Elapsed(c.Duration), clean(c.Model), usage(c.Usage))
	if c.Usage.Generation <= 0 && c.Usage.Output != nil && c.Duration > 0 {
		fmt.Fprintf(b, " · %.1f tok/s end-to-end", float64(*c.Usage.Output)/c.Duration.Seconds())
	}
}

func usage(u chat.Usage) string {
	var b strings.Builder
	if u.Input != nil {
		fmt.Fprintf(&b, " · %d input tokens", *u.Input)
	}
	if u.Output != nil {
		fmt.Fprintf(&b, " · %d output tokens", *u.Output)
		if u.Generation > 0 {
			fmt.Fprintf(&b, " · %.1f tok/s generation", float64(*u.Output)/u.Generation.Seconds())
		}
	}
	return b.String()
}
