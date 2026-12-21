//go:build integration

package main

import (
	"bufio"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A request that is mid-flight when the shutdown starts is finished, not cut: Shutdown waits for the
// active connection, Close would reset it. The body is sent in two halves around the cancellation.
func TestAnInFlightRequestIsFinishedByTheGracefulShutdown(t *testing.T) {
	b := boot(t, pgtest.URL(t), map[string]string{"SHUTDOWN_DRAIN_DELAY": "0s"})
	body := dayBody
	conn, err := net.Dial("tcp", strings.TrimPrefix(b.base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	head := "POST /sites/WH1/shift-patterns HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nIdempotency-Key: inflight-1\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n"
	half := len(body) / 2
	if _, err := conn.Write([]byte(head + body[:half])); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the server has read the headers: the connection is active
	b.cancel()
	time.Sleep(300 * time.Millisecond) // the shutdown has started
	if _, err := conn.Write([]byte(body[half:])); err != nil {
		t.Fatalf("the connection was cut by the shutdown: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer for the in-flight request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("the in-flight request answered %d, want 201", resp.StatusCode)
	}
	select {
	case err := <-b.done:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the api did not stop after the in-flight request")
	}
}
