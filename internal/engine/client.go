package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ks-agent/internal/config"
)

type Message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func decodeID(raw json.RawMessage) string {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return ""
	}
	if text[0] == '"' {
		var id string
		if err := json.Unmarshal(raw, &id); err != nil {
			return ""
		}
		return id
	}
	return text
}

type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)
type EventHandler func(params json.RawMessage)

type Client struct {
	cfg     *config.Config
	handler Handler
	events  EventHandler

	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	pending map[string]chan Message
	seq     atomic.Uint64
	started bool
}

func New(cfg *config.Config, handler Handler, events EventHandler) *Client {
	return &Client{cfg: cfg, handler: handler, events: events, pending: map[string]chan Message{}}
}

func (c *Client) Start() error {
	c.mu.Lock()
	if c.started && c.cmd != nil && c.cmd.Process != nil {
		c.mu.Unlock()
		return nil
	}
	bin := c.cfg.EngineBin
	if _, err := os.Stat(bin); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("agent engine not found at %s (run scripts/build.sh)", bin)
	}
	cmd := exec.Command(bin)
	cmd.Env = os.Environ()
	cmd.Env = append(cmd.Env, "KS_ROOT_DIR="+c.cfg.Root, "KS_TOOL_OUTPUT_LIMIT_CHARS="+strconv.Itoa(c.cfg.ToolOutputLimit), "KS_SHELL_TIMEOUT_MS="+strconv.Itoa(c.cfg.ShellTimeoutMS))
	if c.cfg.EngineDebug {
		cmd.Stderr = os.Stderr
	} else {
		cmd.Stderr = log.Writer()
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.mu.Unlock()
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.mu.Unlock()
		return err
	}
	if err := cmd.Start(); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("cannot start agent engine: %w", err)
	}
	c.cmd = cmd
	c.stdin = stdin
	c.started = true
	c.mu.Unlock()
	go c.readLoop(stdout)
	return nil
}

func (c *Client) readLoop(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 256*1024), 16*1024*1024)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		var msg Message
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		id := decodeID(msg.ID)
		if id != "" && len(msg.Method) == 0 {
			c.mu.Lock()
			ch := c.pending[id]
			if ch != nil {
				delete(c.pending, id)
			}
			c.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		if msg.Method == "agent.event" {
			if c.events != nil {
				params := msg.Params
				go c.events(params)
			}
			continue
		}
		if msg.Method != "" && id != "" {
			go c.handleRequest(id, msg.Method, msg.Params)
		}
	}
	c.mu.Lock()
	c.started = false
	cmd := c.cmd
	pending := c.pending
	c.pending = map[string]chan Message{}
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- Message{Error: &struct {
			Message string `json:"message"`
		}{Message: "agent engine stopped"}}
	}
	_ = stdout
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Wait()
	}
}

func (c *Client) handleRequest(id, method string, params json.RawMessage) {
	if c.handler == nil {
		c.write(map[string]any{"id": json.RawMessage(id), "error": map[string]string{"message": "no handler"}})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	result, err := c.handler(ctx, method, params)
	if err != nil {
		c.write(map[string]any{"id": json.RawMessage(id), "error": map[string]string{"message": err.Error()}})
		return
	}
	c.write(map[string]any{"id": json.RawMessage(id), "result": result})
}

func (c *Client) write(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stdin == nil {
		return fmt.Errorf("agent engine is not running")
	}
	_, err = c.stdin.Write(data)
	return err
}

func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	if err := c.Start(); err != nil {
		return err
	}
	id := strconv.FormatUint(c.seq.Add(1), 10)
	msg := map[string]any{"id": id, "method": method, "params": params}
	if params == nil {
		msg["params"] = map[string]any{}
	}
	ch := make(chan Message, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.write(msg); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("%s", resp.Error.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	}
}

func (c *Client) Stop() {
	c.mu.Lock()
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	c.stdin = nil
	c.mu.Unlock()
}
