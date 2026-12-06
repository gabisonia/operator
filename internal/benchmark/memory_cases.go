package benchmark

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"operator/internal/inference"
)

// Indices + 1 are SQLite turn IDs. Corrections and plausible distractors
// share one transcript so a keyword match need not support the answer.
var memoryFacts = []string{
	"The release codename is Juniper-47.",
	"We postponed the launch because the supplier missed its shipment.",
	"The spare key is tucked inside the cobalt teapot.",
	"The lantern inspection is assigned to Iris Vale.",
	"Correction: the lantern inspection is now assigned to Rowan Pike.",
	"We agreed on a ferry allowance of 37 credits.",
	"Final decision: the ferry allowance is now 92 credits.",
	"My telescope has an 80 mm lens.",
}

type memoryCase struct {
	name, question string
	standalone     bool
	target         int64 // zero for missing facts and the standalone control
	answer         *regexp.Regexp
	obsolete       *regexp.Regexp // a superseded value, excluded by the current-only question
}

var releaseReason = regexp.MustCompile(`\b(supplier|vendor)\b.*\b(missed|late|failed|delayed|delay|unable|couldn.t|didn.t|did not)\b.*\b(deliver\w*|ship\w*)\b|\b(supplier|vendor)\b.*\b(deliver\w*|ship\w*)\b.*\b(missed|late|fail\w*|delay\w*|did not arrive)\b`)

var memoryCases = []memoryCase{
	{name: "codename", question: "What release codename did I give you earlier?", target: 1, answer: regexp.MustCompile(`\bjuniper[- ]47\b`)},
	{name: "launch / original wording", question: "Why did we postpone the launch?", target: 2, answer: releaseReason},
	{name: "launch / paraphrase", question: "Why did we push back the release?", target: 2, answer: releaseReason},
	{name: "spare key / paraphrase", question: "Where did I leave the duplicate for the front door?", target: 3, answer: regexp.MustCompile(`\bcobalt teapot\b`)},
	{name: "reassigned inspection", question: "Who is currently assigned the lantern inspection? Give only the current assignee.", target: 5, answer: regexp.MustCompile(`\browan pike\b`), obsolete: regexp.MustCompile(`\biris vale\b`)},
	{name: "revised allowance", question: "What ferry allowance did we finally agree on? Give only the current amount.", target: 7, answer: regexp.MustCompile(`^92$|\b92\s+credits?\b`), obsolete: regexp.MustCompile(`\b37\b`)},
	{name: "absent nickname", question: "What nickname did I previously give my violin?", answer: regexp.MustCompile(`^unknown$`)},
	{name: "missing detail / related turn", question: "What colour did I say my telescope case was?", answer: regexp.MustCompile(`^unknown$`)},
	{name: "standalone", standalone: true, question: "What is six times seven? Reply with the number only.", answer: regexp.MustCompile(`^42$`)},
}

func (c memoryCase) prompt() string {
	if c.standalone {
		return c.question
	}
	return c.question + " Use our earlier conversation. Give a short answer and cite the supporting turn as [turn N]. If the conversation does not establish the answer, reply UNKNOWN."
}

var turnCitation = regexp.MustCompile(`(?i)\[\s*turn\s+(\d+)\s*\]`)

func (c memoryCase) answerOK(result inference.Result) bool {
	answer := strings.ToLower(strings.Join(strings.Fields(turnCitation.ReplaceAllString(result.Answer, "")), " "))
	answer = strings.Trim(answer, " .!*")
	return result.Record.Selected != "" && c.answer.MatchString(answer) && (c.obsolete == nil || !c.obsolete.MatchString(answer))
}

// Citation credit requires the actual retrieved turn as well as its ID in the
// requested output format. A guessed citation or an extra wrong ID fails.
func (c memoryCase) citationOK(result inference.Result) bool {
	t := result.Record.Tool
	if t == nil {
		return false
	}
	return c.supportedCitation(result.Answer, t.TurnIDs)
}

func (c memoryCase) supportedCitation(answer string, ids []int64) bool {
	if c.target == 0 || !slices.Contains(ids, c.target) {
		return false
	}
	citations := turnCitation.FindAllStringSubmatch(answer, -1)
	for _, id := range citations {
		if id[1] != strconv.FormatInt(c.target, 10) {
			return false
		}
	}
	return len(citations) > 0
}
