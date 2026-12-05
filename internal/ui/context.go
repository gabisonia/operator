package ui

import (
	"fmt"
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"operator/internal/chat"
)

var sessionName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// OpenSession selects a persistent chat or starts a temporary chat with "-".
func (m *Model) OpenSession(name string) error {
	var state chat.Session
	if name != "-" {
		if !sessionName.MatchString(name) {
			return fmt.Errorf("use a session name of 1–64 letters, digits, dots, underscores or hyphens, beginning with a letter or digit")
		}
		var err error
		state, err = m.repo.OpenSession(m.ctx, name, m.engine.Config.HistoryTurns)
		if err != nil {
			return err
		}
	}
	m.history.Restore(state.Turns, state.Summary)
	m.session = chat.Session{Name: state.Name, Version: state.Version, Note: state.Note}
	m.lastContext = ""
	return nil
}

func (m *Model) clearContext() error {
	if m.session.Name != "" {
		if err := m.repo.ClearSession(m.ctx, m.session); err != nil {
			return err
		}
		m.session.Version++
	}
	m.history.Clear()
	m.session.Note = ""
	m.lastContext = ""
	return nil
}

func (m *Model) commitAnswer(query, answer string) error {
	if m.session.Name != "" {
		if err := m.repo.SaveSessionTurn(m.ctx, m.session, chat.Turn{User: query, Assistant: answer}); err != nil {
			return err
		}
		m.session.Version++
	}
	m.history.Commit(query, answer)
	return nil
}

func (m *Model) contextCommand(command, arg string) tea.Cmd {
	switch command {
	case "/session":
		if arg != "" {
			if err := m.OpenSession(arg); err != nil {
				return printLine(err.Error())
			}
		}
	case "/sessions":
		if arg != "" {
			return printLine("Usage: /sessions")
		}
		names, err := m.repo.Sessions(m.ctx)
		if err != nil {
			return printLine(err.Error())
		}
		if len(names) == 0 {
			return printLine("No saved sessions. Use /session NAME to start one.")
		}
		return printLine(strings.Join(names, "\n"))
	case "/note":
		if arg != "" {
			note := arg
			if arg == "-" {
				note = ""
			}
			if _, _, err := m.history.Prompt("", note, m.engine.Config.ContextBytes); err != nil {
				return printLine(err.Error())
			}
			if m.session.Name != "" {
				if err := m.repo.SetSessionNote(m.ctx, m.session, note); err != nil {
					return printLine(err.Error())
				}
				m.session.Version++
			}
			m.session.Note = note
		}
		if m.session.Note == "" {
			return printLine("No pinned note.")
		}
		return printLine("Pinned note\n" + m.session.Note)
	case "/recall":
		if arg == "" || m.session.Name == "" {
			return printLine("Use /recall TEXT in a named session to search its saved turns.")
		}
		turns, err := m.repo.Recall(m.ctx, m.session.Name, arg)
		if err != nil {
			return printLine(err.Error())
		}
		if len(turns) == 0 {
			return printLine("No matching saved turns.")
		}
		var b strings.Builder
		for _, t := range turns {
			fmt.Fprintf(&b, "You › %s\nAnswer › %s\n", t.User, t.Assistant)
		}
		return printLine(strings.TrimSpace(b.String()))
	case "/context":
		if arg != "" {
			return printLine("Usage: /context")
		}
	}
	name := m.session.Name
	if name == "" {
		name = "(temporary)"
	}
	status := fmt.Sprintf("Session %s · %d recent turns · %d pinned note bytes · %d-byte prompt budget", name, len(m.history.Messages())/2, len(m.session.Note), m.engine.Config.ContextBytes)
	if m.lastContext != "" {
		status += "\n" + m.lastContext
	} else if s := m.history.Summary(); s.Turns > 0 {
		status += fmt.Sprintf("\nRolling summary from %d older turns:\n%s", s.Turns, s.Text)
	}
	return printLine(status)
}
