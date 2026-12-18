package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/esdras-schonevald/open-warden/internal/config"
	"github.com/esdras-schonevald/open-warden/internal/warden"
)

func TestBuildQueueBatchJoinsInOrder(t *testing.T) {
	queue := []queuedPrompt{{id: 1, text: "first"}, {id: 2, text: "second"}}
	batch := buildQueueBatch(queue, 0, 4)
	if batch.text != "first\n\nsecond" {
		t.Fatalf("batch text = %q", batch.text)
	}
	if len(batch.queued) != 2 || batch.queued[0].id != 1 || batch.queued[1].id != 2 {
		t.Fatalf("batch ids = %+v", batch.queued)
	}
}

func TestBuildQueueBatchSplitsByContextBudget(t *testing.T) {
	first := strings.Repeat("a", 40)  // 10 estimated tokens at divisor 4
	second := strings.Repeat("b", 20) // 5 tokens
	third := strings.Repeat("c", 40)  // 10 tokens
	queue := []queuedPrompt{{id: 1, text: first}, {id: 2, text: second}, {id: 3, text: third}}
	batch := buildQueueBatch(queue, 15, 4)
	if len(batch.queued) != 2 || batch.queued[0].id != 1 || batch.queued[1].id != 2 {
		t.Fatalf("unexpected split: %+v", batch.queued)
	}
	if !strings.Contains(batch.text, "\n\n") {
		t.Fatalf("batch was not joined: %q", batch.text)
	}
	// The oldest message is always sent even if it alone exceeds the budget.
	batch = buildQueueBatch(queue, 5, 4)
	if len(batch.queued) != 1 || batch.queued[0].id != 1 || batch.text != first {
		t.Fatalf("oversized first message not sent alone: %+v", batch.queued)
	}
}

func TestEnterDuringStreamingQueuesAndStylesUnread(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	m.status = "streaming"

	m.ta.SetValue("first follow-up")
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("queued message must not send immediately")
	}
	m.ta.SetValue("second follow-up")
	_, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.queue) != 2 {
		t.Fatalf("queue length = %d, want 2", len(m.queue))
	}
	if m.ta.Value() != "" {
		t.Fatalf("input was not cleared: %q", m.ta.Value())
	}
	if len(m.messages) != 2 || m.messages[0].delivery != "queued" || m.messages[1].delivery != "queued" {
		t.Fatalf("queued messages missing: %+v", m.messages)
	}
	view := ansi.Strip(m.transcriptContent(100))
	if !strings.Contains(view, "│ you · queued") || strings.Count(view, "│ you · queued") != 2 {
		t.Fatalf("unread styling missing: %q", view)
	}
	if strings.Contains(view, "▌ you") {
		t.Fatalf("queued messages styled as delivered: %q", view)
	}
	status := ansi.Strip(m.inputStatus())
	if !strings.Contains(status, "2 queued") || !strings.Contains(status, "together") {
		t.Fatalf("queue status missing: %q", status)
	}
}

func TestQueuedBatchMarksDeliveredAfterSend(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	m.ta.SetValue("first")
	_, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	m.ta.SetValue("second")
	_, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	saved := append([]queuedPrompt(nil), m.queue...)

	m.streaming = false
	m.status = "idle"
	if cmd := m.startQueuedTurn(); cmd == nil {
		t.Fatal("startQueuedTurn returned no command")
	}
	if len(m.queue) != 0 {
		t.Fatalf("queue not consumed: %+v", m.queue)
	}
	if !m.streaming {
		t.Fatal("turn did not enter streaming state")
	}
	if m.messages[0].delivery != "queued" || m.messages[1].delivery != "queued" {
		t.Fatal("messages marked delivered before send succeeded")
	}
	_, _ = m.Update(sentMsg{queued: saved})
	if m.messages[0].delivery != "sent" || m.messages[1].delivery != "sent" {
		t.Fatalf("messages not marked sent: %+v", m.messages)
	}
	view := ansi.Strip(m.transcriptContent(100))
	if strings.Count(view, "▌ you") != 2 || strings.Contains(view, "queued") {
		t.Fatalf("delivered styling wrong: %q", view)
	}
}

func TestSendFailureRestoresQueuedBatch(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.queue = []queuedPrompt{{id: 1, text: "follow-up"}}
	m.messages = append(m.messages, message{role: roleUser, text: "follow-up", delivery: "queued", queueID: 1})
	m.streaming = false
	m.status = "idle"
	cmd := m.startQueuedTurn()
	if cmd == nil {
		t.Fatal("startQueuedTurn returned no command")
	}
	_, _ = m.Update(sentMsg{err: errors.New("rate limited"), queued: []queuedPrompt{{id: 1, text: "follow-up"}}})
	if len(m.queue) != 1 || m.queue[0].text != "follow-up" {
		t.Fatalf("failed batch not restored: %+v", m.queue)
	}
	if m.streaming || m.status != "error" {
		t.Fatalf("state after failure: streaming=%v status=%q", m.streaming, m.status)
	}
	queuedFound := false
	for _, msg := range m.messages {
		if msg.role == roleUser && msg.text == "follow-up" && msg.delivery == "queued" {
			queuedFound = true
		}
	}
	if !queuedFound {
		t.Fatalf("failed message no longer queued: %+v", m.messages)
	}
	if !strings.Contains(ansi.Strip(m.View()), "rate limited") {
		t.Fatalf("send error missing: %q", ansi.Strip(m.View()))
	}
}

func TestQueuedSplitKeepsNewestForNextTurn(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.opts.Cfg.ContextWindow = config.Tokens(20)
	m.opts.Cfg.Run.OutputHeadroom = 0
	m.opts.Cfg.Run.EstDivisor = 4
	first := strings.Repeat("a", 80)  // 20 tokens, fits only by oldest-always rule
	second := strings.Repeat("b", 80) // stays queued for next turn
	m.queue = []queuedPrompt{{id: 1, text: first}, {id: 2, text: second}}
	m.messages = append(m.messages,
		message{role: roleUser, text: first, delivery: "queued", queueID: 1},
		message{role: roleUser, text: second, delivery: "queued", queueID: 2},
	)
	if cmd := m.startQueuedTurn(); cmd == nil {
		t.Fatal("first batch not started")
	}
	if len(m.queue) != 1 || m.queue[0].id != 2 {
		t.Fatalf("unexpected remaining queue: %+v", m.queue)
	}
	_, _ = m.Update(sentMsg{queued: []queuedPrompt{{id: 1, text: first}}})
	if m.messages[0].delivery != "sent" || m.messages[1].delivery != "queued" {
		t.Fatalf("batch styling wrong: %+v", m.messages)
	}
	// End the first turn; the remaining queue becomes the next turn.
	m.handleEvent(warden.SessionEvent{Kind: warden.EventExecutionOK, SessionID: "ses_test"})
	if m.streaming {
		t.Fatal("turn did not finish")
	}
	if cmd := m.startQueuedTurn(); cmd == nil {
		t.Fatal("remaining batch was not started")
	}
	if len(m.queue) != 0 {
		t.Fatalf("remaining queue not consumed: %+v", m.queue)
	}
	_, _ = m.Update(sentMsg{queued: []queuedPrompt{{id: 2, text: second}}})
	if m.messages[1].delivery != "sent" {
		t.Fatalf("second message not marked sent: %+v", m.messages[1])
	}
}

func TestInteractionHasPriorityOverQueue(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	m.interaction = &warden.Interaction{ID: "frm_1", Kind: "question", AllowText: true, Options: []warden.QuestionOption{{Value: "Go"}}}
	m.ta.SetValue("queued text")
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("interaction answer did not produce a command")
	}
	if len(m.queue) != 0 {
		t.Fatalf("text was queued instead of answering interaction: %+v", m.queue)
	}
	if m.interaction != nil {
		t.Fatal("interaction was not cleared")
	}
}

func TestTurnOutputStaysBeforeQueuedMessages(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	m.ta.SetValue("follow-up")
	_, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventTextDelta, SessionID: "ses_test", Text: "current turn reply"})
	m.handleEvent(warden.SessionEvent{Kind: warden.EventExecutionOK, SessionID: "ses_test"})
	if len(m.messages) != 2 {
		t.Fatalf("unexpected messages: %+v", m.messages)
	}
	if m.messages[0].role != roleAssistant || m.messages[1].role != roleUser || m.messages[1].delivery != "queued" {
		t.Fatalf("queued message order wrong: %+v", m.messages)
	}
}

func TestSlashCommandBlockedWhileStreaming(t *testing.T) {
	m := testModel(t)
	m.session = &warden.Session{ID: "ses_test"}
	m.streaming = true
	m.messages = append(m.messages, message{role: roleUser, text: "working"})
	m.ta.SetValue("/clear")
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("slash command should not run while streaming")
	}
	if len(m.queue) != 0 {
		t.Fatalf("slash command was queued: %+v", m.queue)
	}
	if m.ta.Value() != "" {
		t.Fatalf("blocked slash command left input text: %q", m.ta.Value())
	}
	for _, msg := range m.messages {
		if msg.role == roleCommand {
			t.Fatalf("blocked slash command should not echo: %+v", m.messages)
		}
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "commands are unavailable") {
		t.Fatalf("missing command-blocked notice: %q", view)
	}
}
