package mcp

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestJSONRPCErrorFormat(t *testing.T) {
	err := &JSONRPCError{Code: -32600, Message: "invalid request"}
	want := "JSON-RPC error -32600: invalid request"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestTransportSendRequestResponse(t *testing.T) {
	// Pipe 1: client writes → server reads
	sr1, cw1 := io.Pipe()
	// Pipe 2: server writes → client reads
	cr2, sw2 := io.Pipe()

	clientTransport := NewTransport(cr2, cw1)
	defer clientTransport.Close()

	// Server goroutine: read request, write response.
	go func() {
		defer sw2.Close()

		buf := make([]byte, 4096)
		n, err := sr1.Read(buf)
		if err != nil {
			return
		}
		var req JSONRPCRequest
		if err := json.Unmarshal(buf[:n], &req); err != nil {
			return
		}
		resp := JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  json.RawMessage(`{"status":"ok"}`),
		}
		data, _ := json.Marshal(resp)
		data = append(data, '\n')
		sw2.Write(data)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := clientTransport.SendRequest(ctx, "test/method", map[string]any{"key": "value"})
	if err != nil {
		t.Fatalf("SendRequest: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}
	if string(resp.Result) != `{"status":"ok"}` {
		t.Errorf("result = %q", string(resp.Result))
	}
}

func TestTransportSendNotification(t *testing.T) {
	// For notifications, we only need to verify they're written correctly.
	var buf strings.Builder
	transport := NewTransport(strings.NewReader(""), &buf)
	defer transport.Close()

	if err := transport.SendNotification("test/notification", map[string]any{"key": "val"}); err != nil {
		t.Fatalf("SendNotification: %v", err)
	}

	data := strings.TrimSpace(buf.String())
	var notif JSONRPCNotification
	if err := json.Unmarshal([]byte(data), &notif); err != nil {
		t.Fatalf("unmarshal notification: %v (data: %q)", err, data)
	}
	if notif.Method != "test/notification" {
		t.Errorf("method = %q", notif.Method)
	}
	if notif.JSONRPC != "2.0" {
		t.Errorf("jsonrpc = %q", notif.JSONRPC)
	}
}

func TestTransportErrorResponse(t *testing.T) {
	sr1, cw1 := io.Pipe()
	cr2, sw2 := io.Pipe()

	clientTransport := NewTransport(cr2, cw1)
	defer clientTransport.Close()

	go func() {
		defer sw2.Close()

		buf := make([]byte, 4096)
		n, err := sr1.Read(buf)
		if err != nil {
			return
		}
		var req JSONRPCRequest
		if err := json.Unmarshal(buf[:n], &req); err != nil {
			return
		}
		resp := JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &JSONRPCError{Code: -32601, Message: "method not found"},
		}
		data, _ := json.Marshal(resp)
		data = append(data, '\n')
		sw2.Write(data)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := clientTransport.SendRequest(ctx, "nonexistent", nil)
	if err != nil {
		t.Fatalf("SendRequest: %v", err)
	}
	if resp.Error == nil {
		t.Fatal("expected error in response")
	}
	if resp.Error.Code != -32601 {
		t.Errorf("error code = %d, want -32601", resp.Error.Code)
	}
}

func TestTransportContextCancel(t *testing.T) {
	// Create a transport where the read side never produces data.
	r, _ := io.Pipe()
	var buf strings.Builder

	clientTransport := NewTransport(r, &buf)
	defer clientTransport.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := clientTransport.SendRequest(ctx, "test", nil)
	if err == nil {
		t.Fatal("expected error from cancelled context")
	}
}

func TestParseResult(t *testing.T) {
	var target map[string]any
	if err := parseResult(json.RawMessage(`{"key":"value"}`), &target); err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if target["key"] != "value" {
		t.Errorf("key = %v", target["key"])
	}

	if err := parseResult(nil, &target); err == nil {
		t.Error("expected error for nil result")
	}
}
