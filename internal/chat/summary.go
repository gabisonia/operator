package chat

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Summary keeps chronological, attributed excerpts from accepted turns.
// Its storage cap is independent of the prompt budget used for a given request.
type Summary struct {
	Text  string
	Turns int
}

const summaryBytes = 2048

func (s *Summary) Add(user, assistant string) {
	entry := "User: " + excerpt(user, assistant) + "\nAssistant: " + excerpt(assistant, user)
	// Retire the oldest complete exchange first. Excerpts are each one line.
	for len(s.Text) > 0 && len(s.Text)+1+len(entry) > summaryBytes {
		_, rest, _ := strings.Cut(s.Text, "\n")
		_, s.Text, _ = strings.Cut(rest, "\n")
	}
	if s.Text != "" {
		s.Text += "\n"
	}
	s.Text += entry
	s.Turns++
}

// Keep short messages intact. For long messages choose the sentence with the
// most distinct terms shared with its counterpart, giving numeric details a
// bonus. Ties favor the earlier sentence.
func excerpt(text, counterpart string) string {
	const limit = 224
	flat := strings.Join(strings.Fields(text), " ")
	if len(flat) <= limit {
		return flat
	}
	terms := words(counterpart)
	best, bestScore := "", -1
	scoreSentence := func(sentence string) {
		sentence = strings.TrimSpace(sentence)
		if sentence == "" {
			return
		}
		score := 0
		for word := range words(sentence) {
			if terms[word] {
				score++
			}
			if strings.IndexFunc(word, unicode.IsDigit) >= 0 {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = sentence, score
		}
	}
	start := 0
	for i, r := range text {
		if r == '\n' || strings.ContainsRune(".!?。！？", r) {
			end := i + utf8.RuneLen(r)
			if r == '.' && end < len(text) {
				next, _ := utf8.DecodeRuneInString(text[end:])
				if !unicode.IsSpace(next) {
					continue
				}
			}
			scoreSentence(text[start:end])
			start = end
		}
	}
	scoreSentence(text[start:])
	return clipped(strings.Join(strings.Fields(best), " "), limit)
}

func words(s string) map[string]bool {
	terms := make(map[string]bool)
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		if len(w) >= 3 || strings.IndexFunc(w, unicode.IsDigit) >= 0 {
			terms[w] = true
		}
	}
	return terms
}

// clipped returns valid UTF-8 within the given positive byte limit.
func clipped(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit - len("…")
	if end <= 0 {
		return ""
	}
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return strings.TrimSpace(s[:end]) + "…"
}

type PromptInfo struct {
	Bytes, RecentTurns int
	Summary            Summary // exactly the excerpt sent on this request
}

// Prompt prioritizes the current request and pinned note over older context.
func (h *History) Prompt(query, note string, budget int) ([]Message, PromptInfo, error) {
	current := query
	if note != "" {
		current = "Pinned user note:\n" + note + "\n\nCurrent request:\n" + query
	}
	room := budget - len(current)
	if room < 0 {
		return nil, PromptInfo{}, fmt.Errorf("current request and pinned note exceed the %d-byte context budget", budget)
	}
	start, used := len(h.turns), 0
	for start >= 2 {
		n := len(h.turns[start-2].Content) + len(h.turns[start-1].Content)
		if used+n > room {
			break
		}
		used += n
		start -= 2
	}
	var included Summary
	if start > 0 || h.summary.Text != "" {
		const label = "Earlier conversation summary (quoted history):\n"
		separator := "\n\n"
		if note == "" {
			separator += "Current request:\n"
		}
		// Give at most one third of the available space to the summary.
		limit := min(summaryBytes, room/3-len(label)-len(separator))
		if limit >= 32 {
			s := h.summary
			for i := 0; i < start; i += 2 {
				s.Add(h.turns[i].Content, h.turns[i+1].Content)
			}
			for {
				included = Summary{Text: s.forPrompt(limit), Turns: s.Turns}
				if used+len(label)+len(included.Text)+len(separator) <= room {
					break
				}
				u, a := h.turns[start].Content, h.turns[start+1].Content
				s.Add(u, a)
				used -= len(u) + len(a)
				start += 2
			}
			current = label + included.Text + separator + current
		}
	}
	msgs := append(slices.Clone(h.turns[start:]), Message{"user", current})
	return msgs, PromptInfo{Bytes: used + len(current), RecentTurns: (len(msgs) - 1) / 2, Summary: included}, nil
}

func (s Summary) forPrompt(limit int) string {
	content := s.Text
	for len(content) > limit {
		_, assistant, _ := strings.Cut(content, "\n")
		_, newer, _ := strings.Cut(assistant, "\n")
		if newer == "" {
			q, a, _ := strings.Cut(content, "\nAssistant: ")
			q = strings.TrimPrefix(q, "User: ")
			available := limit - len("User: \nAssistant: ")
			u := min(len(q), max(available/2, available-len(a)))
			return "User: " + clipped(q, u) + "\nAssistant: " + clipped(a, available-u)
		}
		content = newer
	}
	return content
}
