package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestDecodeID(t *testing.T) {
	cases := map[string]string{
		`"1"`:   "1",
		`"r12"`: "r12",
		`12`:    "12",
		`null`:  "",
		`""`:    "",
		` `:     "",
	}
	for raw, want := range cases {
		if got := decodeID(json.RawMessage(raw)); got != want {
			t.Errorf("decodeID(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestHandleRequestWritesStringID(t *testing.T) {
	pr, pw := io.Pipe()
	c := &Client{
		handler: func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
			return map[string]bool{"ok": true}, nil
		},
		stdin:   pw,
		pending: map[string]chan Message{},
	}
	go c.handleRequest("r7", "store.touchChat", json.RawMessage(`{}`))
	line, err := bufio.NewReader(pr).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		t.Fatalf("invalid reply %s: %v", line, err)
	}
	if reply.ID != "r7" {
		t.Fatalf("reply id = %q, want r7", reply.ID)
	}
}

func TestReadLoopPreservesEventOrder(t *testing.T) {
	pr, pw := io.Pipe()
	var got []string
	c := New(nil, nil, func(params json.RawMessage) {
		var payload struct {
			RunID string `json:"runId"`
			Event struct {
				Text string `json:"text"`
			} `json:"event"`
		}
		if err := json.Unmarshal(params, &payload); err != nil {
			t.Error(err)
			return
		}
		got = append(got, payload.Event.Text)
	})
	go c.readLoop(pr)
	for _, text := range []string{"Hel", "lo ", "wor", "ld!"} {
		frame, err := json.Marshal(map[string]any{
			"method": "agent.event",
			"params": map[string]any{
				"runId": "r1",
				"event": map[string]any{"type": "token", "text": text},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pw.Write(append(frame, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(got) < 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	_ = pw.Close()
	if strings.Join(got, "") != "Hello world!" {
		t.Fatalf("events reordered: %#v", got)
	}
}

func TestReadLoopMatchesQuotedResponseID(t *testing.T) {
	pr, pw := io.Pipe()
	c := New(nil, nil, nil)
	ch := make(chan Message, 1)
	c.pending["1"] = ch
	go c.readLoop(pr)
	if _, err := pw.Write([]byte("{\"id\":\"1\",\"result\":{\"ok\":true}}\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-ch:
		if string(msg.Result) != `{"ok":true}` {
			t.Fatalf("result = %s", msg.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("response was not routed to pending call")
	}
	_ = pw.Close()
}
