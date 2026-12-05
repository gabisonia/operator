package chat

import "testing"

func TestBoundedConversation(t *testing.T) {
	h := NewHistory(2)
	h.Commit("one", "local")
	h.Commit("two", "cloud")
	h.Commit("three", "local")
	got, _, err := h.Prompt("four", "", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[0].Content != "two" || got[1].Content != "cloud" || got[4].Role != "user" {
		t.Fatal(got)
	}
	got[0].Content = "changed"
	if h.Messages()[0].Content != "two" {
		t.Fatal("shared transcript")
	}
	h.Clear()
	if len(h.Messages()) != 0 {
		t.Fatal(h.Messages())
	}
	h = NewHistory(0)
	h.Commit("one", "local")
	got, _, err = h.Prompt("two", "", 1024)
	if err != nil || len(got) != 1 {
		t.Fatal(h.Messages())
	}
}

func TestContextBudgetKeepsWholeRecentTurnsAndPinnedNote(t *testing.T) {
	h := NewHistory(5)
	h.Commit("old", "old reply")
	h.Commit("é", "🐟")
	query := "next"
	note := "metric units"
	const wrapper = "Pinned user note:\nmetric units\n\nCurrent request:\nnext"
	budget := len(wrapper) + len("é🐟")
	got, _, err := h.Prompt(query, note, budget)
	if err != nil || len(got) != 3 || got[0].Content != "é" || got[1].Role != "assistant" || got[2] != (Message{"user", wrapper}) {
		t.Fatal(got, err)
	}
	got, _, err = h.Prompt(query, note, budget-1)
	if err != nil || len(got) != 1 || got[0].Content != wrapper {
		t.Fatal(got, err)
	}
	if _, _, err = h.Prompt(query, note, len(wrapper)-1); err == nil {
		t.Fatal("oversized request accepted")
	}
}
