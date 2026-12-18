package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/esdras-schonevald/open-warden/internal/registry"
)

type queuedPrompt struct {
	id   uint64
	text string
}

type queueBatch struct {
	queued []queuedPrompt
	text   string
}

func (m *Model) enqueuePrompt(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.nextQueueID++
	q := queuedPrompt{id: m.nextQueueID, text: text}
	m.queue = append(m.queue, q)
	m.messages = append(m.messages, message{
		role:     roleUser,
		text:     text,
		delivery: "queued",
		queueID:  q.id,
	})
	m.follow = true
	m.render()
}

func (m *Model) submitQueued() tea.Cmd {
	text := strings.TrimSpace(m.ta.Value())
	if text == "" {
		return nil
	}
	if strings.HasPrefix(text, "/") {
		if m.starting || m.streaming {
			m.addNotice("commands are unavailable while a turn is running")
			return nil
		}
		return m.command(text)
	}
	m.ta.Reset()
	m.ta.SetHeight(5)
	m.enqueuePrompt(text)
	m.resizeInput()
	if !m.streaming && !m.starting && m.session != nil {
		return m.startQueuedTurn()
	}
	return nil
}

func (m *Model) appendTranscript(msg message) int {
	cut := len(m.messages)
	for cut > 0 {
		last := m.messages[cut-1]
		if last.role == roleUser && last.delivery == "queued" {
			cut--
			continue
		}
		break
	}
	m.messages = append(m.messages, message{})
	copy(m.messages[cut+1:], m.messages[cut:])
	m.messages[cut] = msg
	if m.assistantIdx >= cut {
		m.assistantIdx++
	}
	if m.reasoningIdx >= cut {
		m.reasoningIdx++
	}
	return cut
}

func (m *Model) markDelivery(ids []uint64, state string) {
	if len(ids) == 0 {
		return
	}
	want := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	for i := range m.messages {
		if want[m.messages[i].queueID] {
			m.messages[i].delivery = state
		}
	}
}

func (m *Model) contextBudgetTokens() int {
	limit := 0
	if m.opts.Cfg != nil {
		limit = int(m.opts.Cfg.ContextWindow)
	}
	if limit <= 0 {
		if model, ok := registry.Resolve(m.currentModel()); ok {
			limit = model.Context
		}
	}
	if limit <= 0 {
		return 0
	}
	reserve := 0
	if m.opts.Cfg != nil {
		reserve = m.opts.Cfg.Run.OutputHeadroom
		if cap := m.opts.Cfg.Economy.OutputCap(); cap > reserve {
			reserve = cap
		}
	}
	if reserve < 0 {
		reserve = 0
	}
	if reserve >= limit {
		reserve = limit / 4
	}
	return limit - reserve
}

func estimateQueueTokens(text string, divisor float64) int {
	if divisor <= 0 {
		divisor = 4
	}
	n := int(float64(len(text)) / divisor)
	if n < 1 {
		return 1
	}
	return n
}

func buildQueueBatch(queue []queuedPrompt, budgetTokens int, divisor float64) queueBatch {
	var out queueBatch
	if len(queue) == 0 {
		return out
	}
	var texts []string
	used := 0
	for _, item := range queue {
		est := estimateQueueTokens(item.text, divisor)
		if len(texts) > 0 && budgetTokens > 0 && used+est > budgetTokens {
			break
		}
		texts = append(texts, item.text)
		out.queued = append(out.queued, item)
		used += est
	}
	out.text = strings.Join(texts, "\n\n")
	return out
}

func (m *Model) queueDivisor() float64 {
	if m.opts.Cfg != nil && m.opts.Cfg.Run.EstDivisor > 0 {
		return m.opts.Cfg.Run.EstDivisor
	}
	return 4
}

func (m *Model) startQueuedTurn() tea.Cmd {
	if len(m.queue) == 0 || m.session == nil || m.streaming || m.starting {
		return nil
	}
	batch := buildQueueBatch(m.queue, m.contextBudgetTokens(), m.queueDivisor())
	if len(batch.queued) == 0 {
		return nil
	}
	m.queue = m.queue[len(batch.queued):]
	m.trimTranscript()
	m.assistantIdx, m.reasoningIdx = -1, -1
	m.canRetry = false
	m.beginTurn()
	m.follow = true
	m.opts.Warden.AgentMode = m.agentMode
	m.streaming = true
	m.status = "streaming"
	m.render()
	sess := m.session
	ctx := m.opts.Context
	return func() tea.Msg {
		return sentMsg{err: sess.Send(ctx, batch.text), queued: batch.queued}
	}
}

func queueStatusText(n int) string {
	if n == 1 {
		return "1 queued · sent after this turn"
	}
	return fmt.Sprintf("%d queued · sent together after this turn", n)
}
