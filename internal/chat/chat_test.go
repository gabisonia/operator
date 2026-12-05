package chat

import "testing"

func TestBoundedConversation(t *testing.T) {
	h := NewHistory(2)
	h.Commit("one", "local")
	h.Commit("two", "cloud")
	h.Commit("three", "local")
	got := h.Prompt("four")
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
	if len(h.Prompt("two")) != 1 {
		t.Fatal(h.Messages())
	}
}
