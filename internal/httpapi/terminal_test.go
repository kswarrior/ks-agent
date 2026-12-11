package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestTerminalWebSocketEcho(t *testing.T) {
	h := testServer(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	project := decode[map[string]any](t, request(t, h, "POST", "/api/projects", map[string]any{"name": "terminal"}))
	projectID, _ := project["id"].(string)
	if projectID == "" {
		t.Fatal("project id missing")
	}
	defer request(t, h, "DELETE", "/api/projects/"+projectID+"/terminal/1", nil)

	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/projects/" + projectID + "/terminal?terminal=1&cols=80&rows=24"
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial terminal: %v", err)
	}
	defer conn.Close()
	payload, _ := json.Marshal(map[string]string{"type": "data", "data": "echo ks-terminal-ok\n"})
	if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
		t.Fatalf("write terminal: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var output strings.Builder
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		_, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		output.Write(data)
		if strings.Contains(output.String(), "ks-terminal-ok") {
			return
		}
	}
	t.Fatalf("terminal output = %q", output.String())
}
