package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A blocked upload is charged a slot before its body is read.
type heldBody struct {
	started chan struct{}
	release chan struct{}
	body    io.Reader
}

func (b *heldBody) Read(p []byte) (int, error) {
	if b.started != nil {
		close(b.started)
		b.started = nil
		<-b.release
	}
	return b.body.Read(p)
}

func TestComparisonAdmissionAndRecovery(t *testing.T) {
	router := routesWithLimit(1)
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	first := httptest.NewRequest("POST", "/api/compare", &heldBody{started, release, strings.NewReader(validRequest)})
	first.Header.Set("Content-Type", "application/json")
	result := httptest.NewRecorder()
	go func() {
		defer close(finished)
		router.ServeHTTP(result, first)
	}()
	<-started
	defer func() {
		close(release)
		<-finished
		if result.Code != 200 {
			t.Errorf("admitted request got %d", result.Code)
		}
		next := httptest.NewRecorder()
		router.ServeHTTP(next, newComparisonRequest())
		if next.Code != 200 {
			t.Errorf("capacity did not recover: %d", next.Code)
		}
	}()
	busy := httptest.NewRecorder()
	router.ServeHTTP(busy, newComparisonRequest())
	if busy.Code != 503 || busy.Header().Get("Retry-After") != "1" ||
		!strings.Contains(busy.Body.String(), "busy") {
		t.Fatalf("overload: %d %s", busy.Code, busy.Body.String())
	}
	for _, path := range []string{"/healthz", "/", "/app.js"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
		if response.Code != 200 {
			t.Fatalf("%s got %d under overload", path, response.Code)
		}
	}
}

func newComparisonRequest() *http.Request {
	req := httptest.NewRequest("POST", "/api/compare", strings.NewReader(validRequest))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestAdmissionReleasesAfterInvalidRequest(t *testing.T) {
	router := routesWithLimit(1)
	bad := httptest.NewRequest("POST", "/api/compare", strings.NewReader("{}"))
	bad.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, bad)
	if response.Code != 400 {
		t.Fatalf("invalid request got %d", response.Code)
	}
	next := httptest.NewRecorder()
	router.ServeHTTP(next, newComparisonRequest())
	if next.Code != 200 {
		t.Fatalf("capacity leaked: %d", next.Code)
	}
}

func TestGracefulDrain(t *testing.T) {
	for _, force := range []bool{false, true} {
		name := "finish"
		if force {
			name = "deadline"
		}
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			started, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			finish := func() { releaseOnce.Do(func() { close(release) }) }
			defer finish()
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				if force {
					<-r.Context().Done()
					return
				}
				<-release
				_, _ = io.WriteString(w, "done")
			})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			drain := 2 * time.Second
			if force {
				drain = 30 * time.Millisecond
			}
			done := make(chan error, 1)
			go func() { done <- serveUntilCanceled(ctx, server, func() error { return server.Serve(listener) }, drain) }()
			clientDone := make(chan error, 1)
			go func() {
				client := &http.Client{Timeout: 3 * time.Second}
				resp, err := client.Get("http://" + listener.Addr().String())
				if err != nil {
					clientDone <- err
					return
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err == nil && string(body) != "done" {
					err = errors.New("unexpected response")
				}
				clientDone <- err
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("request never entered")
			}
			cancel()
			if !force {
				// Observe the listener close before completing the active request.
				deadline := time.Now().Add(time.Second)
				for {
					conn, err := net.DialTimeout("tcp", listener.Addr().String(), 20*time.Millisecond)
					if err != nil {
						break
					}
					conn.Close()
					if time.Now().After(deadline) {
						t.Fatal("listener still accepting connections")
					}
					time.Sleep(time.Millisecond)
				}
				select {
				case err := <-done:
					t.Fatalf("server returned before drain: %v", err)
				default:
				}
				finish()
			}
			select {
			case err := <-done:
				if force && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected drain timeout, got %v", err)
				}
				if !force && err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("shutdown did not return")
			}
			if err := <-clientDone; (err == nil) == force {
				t.Fatalf("client result: %v (force=%v)", err, force)
			}
		})
	}
}
