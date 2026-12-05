// Package tui is loom's full-screen terminal interface: a scrolling conversation, an input box, and a status bar
// with the meter, in the style of Claude Code. It knows the agent only through Session and its events.
package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"

	"github.com/Sj0605-DataSci/loom/internal/agent"
)

// Session is what the TUI drives.
type Session interface {
	Submit(text string) error
	Run(ctx context.Context) (agent.Status, string)
}

// Info is shown in the welcome box.
type Info struct {
	Version, Model, Provider, Cwd, Session string
}

// Bridge is the agent.Observer that forwards events to the running TUI. Create it before the session, so the
// session can be built with it, then hand it to Run.
type Bridge struct {
	mu sync.Mutex
	p  *tea.Program
}

func (b *Bridge) Observe(e agent.Event) {
	b.mu.Lock()
	p := b.p
	b.mu.Unlock()
	if p != nil {
		p.Send(eventMsg(e))
	}
}

func (b *Bridge) attach(p *tea.Program) {
	b.mu.Lock()
	b.p = p
	b.mu.Unlock()
}

type (
	eventMsg agent.Event
	doneMsg  struct {
		status agent.Status
		err    error
	}
)

// Run shows the TUI until the person quits.
func Run(s Session, b *Bridge, info Info) error {
	m := newModel(s, info)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	m.send = p.Send
	b.attach(p)
	_, err := p.Run()
	b.attach(nil)
	return err
}

var (
	accent   = lipgloss.Color("#D97757")
	faint    = lipgloss.Color("#7A7A7A")
	green    = lipgloss.Color("#5FB97D")
	red      = lipgloss.Color("#E06C75")
	styleDim = lipgloss.NewStyle().Foreground(faint)
	styleAcc = lipgloss.NewStyle().Foreground(accent)
	styleOK  = lipgloss.NewStyle().Foreground(green)
	styleBad = lipgloss.NewStyle().Foreground(red)
	styleYou = lipgloss.NewStyle().Foreground(lipgloss.Color("#CCCCCC"))
	styleBox = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(faint).Padding(0, 1)
)

// entry is one block of the conversation.
type entry struct {
	kind string // welcome | user | assistant | tool | result | note | error
	text string
	ok   bool // tool results: exit 0
}

type model struct {
	session Session
	info    Info
	send    func(tea.Msg)

	entries  []entry
	live     string // assistant text streaming in
	thinking string // last line of streamed thinking
	status   string // the meter
	busy     bool
	cancel   context.CancelFunc
	width    int
	height   int
	ready    bool
	follow   bool // keep the view scrolled to the bottom
	renderer *glamour.TermRenderer
	rendered map[int]string // markdown per entry, for the current width
	vp       viewport.Model
	input    textarea.Model
	spin     spinner.Model
}

func newModel(s Session, info Info) *model {
	in := textarea.New()
	in.Placeholder = "Ask a research question, or give a task…  (Enter to send, Ctrl+J for a new line)"
	in.Prompt = ""
	in.ShowLineNumbers = false
	in.SetHeight(1)
	in.CharLimit = 0
	in.FocusedStyle.CursorLine = lipgloss.NewStyle()
	in.Focus()
	sp := spinner.New(spinner.WithSpinner(spinner.Spinner{
		Frames: []string{"·", "✢", "✳", "✶", "✻", "✽", "✻", "✶", "✳", "✢"}, FPS: 120 * time.Millisecond}),
		spinner.WithStyle(styleAcc))
	return &model{session: s, info: info, input: in, spin: sp, follow: true, rendered: map[int]string{},
		entries: []entry{{kind: "welcome"}}}
}

func (m *model) Init() tea.Cmd { return tea.Batch(textarea.Blink, m.spin.Tick) }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
	case tea.KeyMsg:
		if cmd, handled := m.key(msg); handled {
			m.refresh()
			return m, cmd
		}
	case eventMsg:
		m.event(agent.Event(msg))
	case doneMsg:
		m.busy, m.cancel, m.live, m.thinking = false, nil, "", ""
		if msg.err != nil {
			m.add(entry{kind: "error", text: msg.err.Error()})
		} else if msg.status != agent.StatusDone {
			m.add(entry{kind: "note", text: string(msg.status)})
		}
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		cmds = append(cmds, cmd)
	case tea.MouseMsg:
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		m.follow = m.vp.AtBottom()
		return m, cmd
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	cmds = append(cmds, cmd)
	m.fitInput()
	m.refresh()
	return m, tea.Batch(cmds...)
}

// key handles the keys the TUI owns; the rest go to the input box.
func (m *model) key(k tea.KeyMsg) (tea.Cmd, bool) {
	switch k.String() {
	case "ctrl+c", "esc":
		if m.busy && m.cancel != nil {
			m.cancel()
			m.add(entry{kind: "note", text: "interrupted"})
			return nil, true
		}
		if k.String() == "ctrl+c" {
			return tea.Quit, true
		}
		return nil, true
	case "ctrl+d":
		return tea.Quit, true
	case "pgup", "pgdown", "ctrl+u":
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(k)
		m.follow = m.vp.AtBottom()
		return cmd, true
	case "ctrl+j":
		m.input.InsertString("\n")
		m.fitInput()
		return nil, true
	case "enter":
		return m.submit(), true
	}
	return nil, false
}

func (m *model) submit() tea.Cmd {
	text := strings.TrimSpace(m.input.Value())
	if text == "" || m.busy {
		return nil
	}
	m.input.Reset()
	m.fitInput()
	switch text {
	case "/exit", "/quit":
		return tea.Quit
	case "/status":
		m.add(entry{kind: "note", text: orDefault(m.status, "no model calls yet")})
		return nil
	case "/help":
		m.add(entry{kind: "note", text: "Enter send · Ctrl+J new line · Esc interrupt · PgUp/PgDn scroll · " +
			"/status meter · /exit quit"})
		return nil
	}
	m.add(entry{kind: "user", text: text})
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancel, m.follow = true, cancel, true
	send := m.send
	go func() {
		if err := m.session.Submit(text); err != nil {
			send(doneMsg{err: err})
			return
		}
		status, _ := m.session.Run(ctx)
		send(doneMsg{status: status})
	}()
	return m.spin.Tick
}

func (m *model) event(e agent.Event) {
	switch e.Kind {
	case agent.EventModelStart:
		m.live, m.thinking = "", ""
	case agent.EventDelta:
		if e.Fields["kind"] == "thinking" {
			m.thinking = lastLine(m.thinking + e.Text)
		} else {
			m.live += e.Text
		}
	case agent.EventAssistant:
		m.live = ""
		m.add(entry{kind: "assistant", text: e.Text})
	case agent.EventModelEnd:
		m.status = strings.TrimPrefix(e.Text, "[harness] ")
		if m.live != "" { // streamed text with no assistant event (whitespace only) is dropped
			m.live = ""
		}
	case agent.EventToolStart:
		m.add(entry{kind: "tool", text: describe(e.Fields)})
	case agent.EventToolEnd:
		tail := lastLine(strings.TrimRight(e.Text, "\n"))
		m.add(entry{kind: "result", text: preview(e.Text), ok: strings.HasPrefix(tail, "[exit 0,")})
	case agent.EventNote:
		m.add(entry{kind: "note", text: e.Text})
	case agent.EventError:
		m.add(entry{kind: "error", text: e.Text})
	}
}

func (m *model) add(e entry) { m.entries = append(m.entries, e) }

func (m *model) resize(w, h int) {
	m.width, m.height = w, h
	m.input.SetWidth(w - 6)
	if !m.ready {
		m.vp = viewport.New(w, h)
		m.vp.MouseWheelEnabled = true
		m.ready = true
	}
	m.vp.Width = w
	m.renderer, _ = glamour.NewTermRenderer(glamour.WithStandardStyle("dark"), glamour.WithWordWrap(w-4))
	m.rendered = map[int]string{}
}

// fitInput grows the input box with its text, up to a third of the screen.
func (m *model) fitInput() {
	lines := strings.Count(m.input.Value(), "\n") + 1
	m.input.SetHeight(min(max(lines, 1), max(m.height/3, 1)))
}

func (m *model) refresh() {
	if !m.ready {
		return
	}
	m.vp.Height = max(m.height-m.input.Height()-4, 3)
	m.vp.SetContent(m.conversation())
	if m.follow {
		m.vp.GotoBottom()
	}
}

func (m *model) conversation() string {
	var b strings.Builder
	for i, e := range m.entries {
		b.WriteString(m.render(i, e))
		b.WriteString("\n")
	}
	if m.busy {
		if m.live != "" {
			b.WriteString(styleAcc.Render("⏺ ") + wrap(m.live, m.width-4) + "\n")
		}
		label := "Working…"
		if m.thinking != "" {
			label = "Thinking: " + clip(m.thinking, m.width-20)
		}
		b.WriteString(m.spin.View() + " " + styleAcc.Render(label) + styleDim.Render("  (esc to interrupt)") + "\n")
	}
	return b.String()
}

func (m *model) render(i int, e entry) string {
	switch e.kind {
	case "welcome":
		return styleBox.Width(min(m.width-2, 72)).Render(
			styleAcc.Render("✻ ") + "Welcome to " + lipgloss.NewStyle().Bold(true).Render("loom") + " " +
				styleDim.Render(m.info.Version) + "\n\n" +
				styleDim.Render(fmt.Sprintf("model:   %s via %s\ncwd:     %s\nsession: %s\n\n/help for keys",
					m.info.Model, m.info.Provider, m.info.Cwd, m.info.Session)))
	case "user":
		return styleYou.Render("> " + strings.ReplaceAll(e.text, "\n", "\n  "))
	case "assistant":
		if r, ok := m.rendered[i]; ok {
			return r
		}
		r := strings.Trim(markdown(m.renderer, e.text), "\n")
		r = styleAcc.Render("⏺") + strings.TrimLeft(r, " ")
		m.rendered[i] = r
		return r
	case "tool":
		return styleAcc.Render("⏺ ") + lipgloss.NewStyle().Bold(true).Render(e.text)
	case "result":
		mark := styleOK
		if !e.ok {
			mark = styleBad
		}
		return mark.Render("  ⎿ ") + styleDim.Render(strings.ReplaceAll(e.text, "\n", "\n    "))
	case "error":
		return styleBad.Render("✗ " + e.text)
	default:
		return styleDim.Render("  " + e.text)
	}
}

func (m *model) View() string {
	if !m.ready {
		return ""
	}
	box := styleBox.BorderForeground(faint).Width(m.width - 2).Render(styleAcc.Render("> ") + m.input.View())
	return m.vp.View() + "\n" + box + "\n" + styleDim.Render(" "+clip(orDefault(m.status, m.info.Model), m.width-2))
}

func markdown(r *glamour.TermRenderer, s string) string {
	if r == nil {
		return s
	}
	out, err := r.Render(s)
	if err != nil {
		return s
	}
	return out
}

// preview is a tool result as the person sees it: a few lines and the exit line.
func preview(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) <= 4 {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:3], "\n") + fmt.Sprintf("\n… +%d lines\n", len(lines)-4) + lines[len(lines)-1]
}

func describe(f map[string]any) string {
	in, _ := f["input"].(map[string]any)
	if d, _ := in["description"].(string); d != "" {
		return d
	}
	c, _ := in["command"].(string)
	return clip(strings.SplitN(strings.TrimSpace(c), "\n", 2)[0], 100)
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func wrap(s string, w int) string { return lipgloss.NewStyle().Width(max(w, 10)).Render(s) }

func clip(s string, n int) string {
	if n < 1 || len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
