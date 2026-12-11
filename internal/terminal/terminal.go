package terminal

import (
	"encoding/json"
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
)

type Session struct {
	mu      sync.Mutex
	pty     *os.File
	cmd     *exec.Cmd
	clients map[*websocket.Conn]bool
	buffer  []byte
	closed  bool
}

type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
}

func New() *Manager { return &Manager{sessions: map[string]*Session{}} }

func (m *Manager) GetOrCreate(key, cwd string, cols, rows uint16) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[key]; s != nil {
		return s
	}
	s := &Session{clients: map[*websocket.Conn]bool{}}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}
	cmd := exec.Command(shell)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return s
	}
	s.pty = ptmx
	s.cmd = cmd
	m.sessions[key] = s
	go s.readLoop()
	return s
}

func (s *Session) readLoop() {
	buf := make([]byte, 32768)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			data := append([]byte(nil), buf[:n]...)
			s.mu.Lock()
			s.buffer = append(s.buffer, data...)
			if len(s.buffer) > 256*1024 {
				s.buffer = s.buffer[len(s.buffer)-256*1024:]
			}
			clients := make([]*websocket.Conn, 0, len(s.clients))
			for c := range s.clients {
				clients = append(clients, c)
			}
			s.mu.Unlock()
			for _, c := range clients {
				_ = c.WriteMessage(websocket.TextMessage, data)
			}
		}
		if err != nil {
			break
		}
	}
	s.mu.Lock()
	s.closed = true
	for c := range s.clients {
		_ = c.Close()
	}
	s.clients = map[*websocket.Conn]bool{}
	s.mu.Unlock()
}

func (s *Session) Attach(ws *websocket.Conn, cols, rows uint16) {
	s.mu.Lock()
	s.clients[ws] = true
	buffer := append([]byte(nil), s.buffer...)
	ptmx := s.pty
	s.mu.Unlock()
	if buffer != nil {
		_ = ws.WriteMessage(websocket.TextMessage, buffer)
	}
	if ptmx != nil && cols > 0 && rows > 0 {
		_ = pty.Setsize(ptmx, &pty.Winsize{Cols: cols, Rows: rows})
	}
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			s.mu.Lock()
			delete(s.clients, ws)
			s.mu.Unlock()
			return
		}
		text := string(data)
		if text != "" && text[0] == '{' {
			var control struct {
				Type string `json:"type"`
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
				Data string `json:"data"`
			}
			if json.Unmarshal(data, &control) == nil {
				if control.Type == "resize" && control.Cols > 0 && control.Rows > 0 {
					s.mu.Lock()
					p := s.pty
					s.mu.Unlock()
					if p != nil {
						_ = pty.Setsize(p, &pty.Winsize{Cols: control.Cols, Rows: control.Rows})
					}
					continue
				}
				if control.Type == "data" {
					s.write(control.Data)
					continue
				}
			}
		}
		s.write(text)
	}
}

func (s *Session) write(data string) {
	s.mu.Lock()
	p := s.pty
	s.mu.Unlock()
	if p != nil {
		_, _ = p.WriteString(data)
	}
}

func (m *Manager) Kill(key string) {
	m.mu.Lock()
	s := m.sessions[key]
	delete(m.sessions, key)
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	if s.pty != nil {
		_ = s.pty.Close()
	}
	s.mu.Unlock()
}

func (m *Manager) KillProject(projectID string) {
	m.mu.Lock()
	keys := []string{}
	for key := range m.sessions {
		if len(key) > len(projectID) && key[:len(projectID)] == projectID {
			keys = append(keys, key)
		}
	}
	m.mu.Unlock()
	for _, key := range keys {
		m.Kill(key)
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	keys := []string{}
	for key := range m.sessions {
		keys = append(keys, key)
	}
	m.mu.Unlock()
	for _, key := range keys {
		m.Kill(key)
	}
}
