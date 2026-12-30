package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// ErrCanceled is returned when the user presses Esc/←/Backspace/q during an
// interactive loading screen to cancel and return to the parent menu.
var ErrCanceled = errors.New("canceled")

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const loadingTickInterval = 90 * time.Millisecond

type loadingTickMsg time.Time

type loadingDoneMsg struct {
	err error
}

func loadingTickCmd() tea.Cmd {
	return tea.Tick(loadingTickInterval, func(t time.Time) tea.Msg {
		return loadingTickMsg(t)
	})
}

// LoadingModel renders an alt-screen spinner transition while a slow disk or
// system scan runs in the background.
type LoadingModel struct {
	Title       string
	Message     string
	Frame       int
	StartedAt   time.Time
	Elapsed     time.Duration
	Done        bool
	Canceled    bool
	Interrupted bool
	ConfirmQuit bool
	TaskErr     error
	runFn       func(context.Context) error
	taskCtx     context.Context
	cancelFn    context.CancelFunc
}

// NewLoadingModel constructs a LoadingModel initialized with the current time.
func NewLoadingModel(title, message string) LoadingModel {
	return LoadingModel{
		Title:     title,
		Message:   message,
		StartedAt: time.Now(),
	}
}

func (m LoadingModel) Init() tea.Cmd {
	if m.runFn == nil {
		return loadingTickCmd()
	}
	return tea.Batch(loadingTickCmd(), m.startTaskCmd())
}

func (m LoadingModel) startTaskCmd() tea.Cmd {
	fn := m.runFn
	ctx := m.taskCtx
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		return loadingDoneMsg{err: fn(ctx)}
	}
}

func (m LoadingModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case loadingTickMsg:
		if m.Done || m.Canceled || m.Interrupted {
			return m, nil
		}
		m.Frame = (m.Frame + 1) % len(spinnerFrames)
		if !m.StartedAt.IsZero() {
			m.Elapsed = time.Since(m.StartedAt)
		}
		return m, loadingTickCmd()
	case loadingDoneMsg:
		m.Done = true
		m.TaskErr = msg.err
		return m, tea.Quit
	case tea.KeyMsg:
		if m.ConfirmQuit {
			switch msg.String() {
			case "y", "Y", "enter":
				m.Interrupted = true
				if m.cancelFn != nil {
					m.cancelFn()
				}
				return m, tea.Quit
			default:
				m.ConfirmQuit = false
				return m, nil
			}
		}
		switch msg.String() {
		case "esc", "left", "backspace", "q":
			m.Canceled = true
			if m.cancelFn != nil {
				m.cancelFn()
			}
			return m, tea.Quit
		case "ctrl+c":
			m.ConfirmQuit = true
			return m, nil
		}
	}
	return m, nil
}

func (m LoadingModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render(m.Title) + "\n\n")
	frame := spinnerFrames[m.Frame%len(spinnerFrames)]
	line := cursorStyle.Render(frame) + " " + m.Message
	if m.Elapsed >= 200*time.Millisecond {
		line += subtitleStyle.Render(fmt.Sprintf("  (%.1fs)", m.Elapsed.Seconds()))
	}
	b.WriteString(line + "\n\n")
	if m.ConfirmQuit {
		b.WriteString(warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消") + "\n")
	} else {
		b.WriteString(helpStyle.Render("Esc / ← / q: 取消并返回 • Ctrl+C: 退出") + "\n")
	}
	return b.String()
}

type loadResult[T any] struct {
	val T
	err error
}

// RunWithLoading runs fn behind an alt-screen spinner on real TTYs. On non-TTY
// stdin/stdout it invokes fn directly with zero ANSI output.
func RunWithLoading[T any](ctx context.Context, title, message string, fn func(context.Context) (T, error)) (T, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return fn(ctx)
	}
	resCh := make(chan loadResult[T], 1)
	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	m := NewLoadingModel(title, message)
	m.taskCtx = taskCtx
	m.cancelFn = cancel
	m.runFn = func(c context.Context) error {
		val, err := fn(c)
		resCh <- loadResult[T]{val: val, err: err}
		return err
	}

	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	var zero T
	if err != nil {
		cancel()
		return zero, err
	}
	if fm, ok := final.(LoadingModel); ok {
		if fm.Interrupted {
			cancel()
			return zero, ErrInterrupted
		}
		if fm.Canceled {
			cancel()
			return zero, ErrCanceled
		}
		if fm.Done {
			res := <-resCh
			return res.val, res.err
		}
	}
	cancel()
	return zero, ErrCanceled
}
