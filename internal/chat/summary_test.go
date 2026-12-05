package chat

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExtractiveSummaryAcrossLimits(t *testing.T) {
	h := NewHistory(2)
	h.Commit("What is the telescope delivery date?", strings.Repeat("Background. ", 30)+"The telescope delivery date is May 17.")
	h.Commit("second", "second answer")
	h.Commit("third", "third answer")
	want := "Assistant: The telescope delivery date is May 17."
	msgs, info, err := h.Prompt("when?", "metric units", 1200)
	if err != nil || info.Summary.Turns != 1 || info.RecentTurns != 2 || !strings.Contains(info.Summary.Text, want) {
		t.Fatal(info, err)
	}
	if msgs[0].Content != "second" || !strings.HasSuffix(msgs[4].Content, "Pinned user note:\nmetric units\n\nCurrent request:\nwhen?") {
		t.Fatal(msgs)
	}
	h.Clear()
	if h.Summary() != (Summary{}) {
		t.Fatal(h.Summary())
	}
}

func TestCompactionUnderBytePressure(t *testing.T) {
	h := NewHistory(5)
	h.Commit("Give me the rally location.", strings.Repeat("Details. ", 60)+"The rally location is 東京.")
	h.Commit("Recent 聊天", "OK")
	for budget := 16; budget <= 1200; budget++ {
		msgs, info, err := h.Prompt("next", "", budget)
		if err != nil {
			t.Fatal(err)
		}
		size := 0
		for _, m := range msgs {
			if !utf8.ValidString(m.Content) {
				t.Fatalf("invalid UTF-8 at budget %d", budget)
			}
			size += len(m.Content)
		}
		if info.Bytes != size || size > budget {
			t.Fatal(budget, info, size)
		}
		if budget == 510 && (info.RecentTurns != 1 || info.Summary.Turns != 1 || !strings.Contains(info.Summary.Text, "東京")) {
			t.Fatal(info)
		}
		if budget == 1200 && (info.RecentTurns != 2 || info.Summary.Text != "") {
			t.Fatal("transient compaction displaced history on a later request", info)
		}
	}
}

func TestSummaryStaysBoundedDuringLongChat(t *testing.T) {
	h := NewHistory(1)
	for range 90 {
		h.Commit(strings.Repeat("რ", 250), strings.Repeat("魚", 250))
	}
	s := h.Summary()
	if s.Turns != 89 || len(s.Text) > summaryBytes || !utf8.ValidString(s.Text) || !strings.HasPrefix(s.Text, "User: ") {
		t.Fatal(s)
	}
	h = NewHistory(0)
	h.Commit("old", "private")
	msgs, info, err := h.Prompt("now", "", 12000)
	if err != nil || info.Summary.Turns != 0 || len(msgs) != 1 || msgs[0].Content != "now" {
		t.Fatal(msgs, info, err)
	}
}
