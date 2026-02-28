package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

type EventType string

const (
	EventOutput EventType = "output"
	EventInput  EventType = "input"
	EventExit   EventType = "exit"
	EventError  EventType = "error"
)

type Event struct {
	Type   EventType
	Text   string
	Source string
	Err    error
}

type Manager struct {
	cmd       *exec.Cmd
	ptyFile   *os.File
	stdin     *os.File
	stdout    io.Writer
	events    chan Event
	done      chan struct{}
	writeMu   sync.Mutex
	rawState  *term.State
	restoreMu sync.Mutex
	doneOnce  sync.Once
}

func Start(ctx context.Context, command []string, stdin *os.File, stdout io.Writer) (*Manager, error) {
	if len(command) == 0 {
		return nil, fmt.Errorf("empty command")
	}

	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Env = os.Environ()

	ptyFile, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("start command in pty: %w", err)
	}

	manager := &Manager{
		cmd:     cmd,
		ptyFile: ptyFile,
		stdin:   stdin,
		stdout:  stdout,
		events:  make(chan Event, 32),
		done:    make(chan struct{}),
	}

	manager.enableRawMode()
	manager.forwardWindowSize()
	go manager.copyOutput()
	go manager.copyInput()
	go manager.wait()

	return manager, nil
}

func (m *Manager) PID() int {
	if m == nil || m.cmd == nil || m.cmd.Process == nil {
		return 0
	}
	return m.cmd.Process.Pid
}

func (m *Manager) Events() <-chan Event {
	return m.events
}

func (m *Manager) InjectInput(text string) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	_, err := io.WriteString(m.ptyFile, text)
	return err
}

func (m *Manager) InjectChunks(chunks []string, delay time.Duration) error {
	for i, chunk := range chunks {
		if err := m.InjectInput(chunk); err != nil {
			return err
		}
		if delay > 0 && i < len(chunks)-1 {
			time.Sleep(delay)
		}
	}
	return nil
}

func (m *Manager) Close() error {
	m.shutdown()
	m.restoreTerminal()
	if m.ptyFile != nil {
		return m.ptyFile.Close()
	}
	return nil
}

func (m *Manager) copyOutput() {
	buffer := make([]byte, 4096)
	for {
		n, err := m.ptyFile.Read(buffer)
		if n > 0 {
			chunk := string(buffer[:n])
			if _, writeErr := io.WriteString(m.stdout, chunk); writeErr != nil {
				m.emit(Event{Type: EventError, Err: writeErr})
				return
			}
			m.emit(Event{Type: EventOutput, Text: chunk})
		}
		if err != nil {
			if err != io.EOF && !errors.Is(err, syscall.EIO) && !errors.Is(err, os.ErrClosed) {
				m.emit(Event{Type: EventError, Err: err})
			}
			return
		}
	}
}

func (m *Manager) copyInput() {
	if m.stdin == nil {
		return
	}
	buffer := make([]byte, 4096)
	for {
		n, err := m.stdin.Read(buffer)
		if n > 0 {
			chunk := string(buffer[:n])
			m.writeMu.Lock()
			_, writeErr := m.ptyFile.Write(buffer[:n])
			m.writeMu.Unlock()
			if writeErr != nil {
				m.emit(Event{Type: EventError, Err: writeErr})
				return
			}
			m.emit(Event{Type: EventInput, Source: "local", Text: chunk})
		}
		if err != nil {
			if err != io.EOF && !errors.Is(err, os.ErrClosed) {
				m.emit(Event{Type: EventError, Err: err})
			}
			return
		}
	}
}

func (m *Manager) wait() {
	err := m.cmd.Wait()
	m.restoreTerminal()
	m.emit(Event{Type: EventExit, Err: err})
	m.shutdown()
}

func (m *Manager) enableRawMode() {
	if m.stdin == nil || !term.IsTerminal(int(m.stdin.Fd())) {
		return
	}
	state, err := term.MakeRaw(int(m.stdin.Fd()))
	if err != nil {
		return
	}
	m.rawState = state
}

func (m *Manager) restoreTerminal() {
	m.restoreMu.Lock()
	defer m.restoreMu.Unlock()
	if m.rawState != nil && m.stdin != nil {
		_ = term.Restore(int(m.stdin.Fd()), m.rawState)
		m.rawState = nil
	}
}

func (m *Manager) forwardWindowSize() {
	if m.stdin == nil || !term.IsTerminal(int(m.stdin.Fd())) {
		return
	}
	_ = pty.InheritSize(m.stdin, m.ptyFile)
	windowSize := make(chan os.Signal, 1)
	signal.Notify(windowSize, syscall.SIGWINCH)
	go func() {
		for range windowSize {
			_ = pty.InheritSize(m.stdin, m.ptyFile)
		}
	}()
}

func (m *Manager) emit(event Event) {
	select {
	case <-m.done:
		return
	default:
	}

	select {
	case m.events <- event:
	case <-m.done:
	}
}

func (m *Manager) shutdown() {
	m.doneOnce.Do(func() {
		close(m.done)
	})
}
