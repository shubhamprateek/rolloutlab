package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Exercise the real net/http connection lifecycle, not only a Recorder:
// an unread small body can otherwise keep a rejected socket alive until
// the server-wide upload timeout.
func TestRejectedSlowUploads(t *testing.T) {
	for _, tc := range []struct {
		name, method, media, framing string
		status                       int
		busy                         bool
	}{
		{"busy-length", "POST", "application/json", "Content-Length: 1000\r\n", 503, true},
		{"busy-chunked", "POST", "application/json", "Transfer-Encoding: chunked\r\n", 503, true},
		{"media", "POST", "text/plain", "Content-Length: 1000\r\n", 415, false},
		{"method", "PUT", "application/json", "Content-Length: 1000\r\n", 405, false},
		{"oversize", "POST", "application/json", fmt.Sprintf("Content-Length: %d\r\n", maxBody+1), 413, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			handler := limitComparisons(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Test-Hold") == "true" {
					close(entered)
					<-release
					w.WriteHeader(204)
					return
				}
				apiCompare(w, r)
			}), 1)
			server := httptest.NewUnstartedServer(handler)
			server.Config.ReadTimeout = 8 * time.Second
			server.Start()
			defer server.Close()
			if tc.busy {
				go func() {
					defer close(done)
					r := newComparisonRequest()
					r.Header.Set("X-Test-Hold", "true")
					handler.ServeHTTP(httptest.NewRecorder(), r)
				}()
				defer func() { close(release); <-done }()
				select {
				case <-entered:
				case <-time.After(time.Second):
					t.Fatal("admission not acquired")
				}
			}
			conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err = conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err = fmt.Fprintf(conn, "%s /api/compare HTTP/1.1\r\nHost: localhost\r\nContent-Type: %s\r\n%s\r\n", tc.method, tc.media, tc.framing); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, &http.Request{Method: tc.method})
			if err != nil {
				t.Fatalf("rejection did not arrive before deadline: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("got %d want %d", resp.StatusCode, tc.status)
			}
			if !resp.Close {
				t.Fatal("rejected unread HTTP/1 body must close connection")
			}
			if tc.busy && resp.Header.Get("Retry-After") != "1" {
				t.Fatal("missing retry guidance")
			}
			if _, err = io.ReadAll(resp.Body); err != nil {
				t.Fatal(err)
			}
			if _, err = reader.ReadByte(); err != io.EOF {
				t.Fatalf("rejected connection remained open: %v", err)
			}
		})
	}
}

func TestUnsupportedMediaDoesNotLeakAdmission(t *testing.T) {
	router := routesWithLimit(1)
	r := httptest.NewRequest("POST", "/api/compare", strings.NewReader("unused"))
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatalf("got %d", w.Code)
	}
	w = httptest.NewRecorder()
	router.ServeHTTP(w, newComparisonRequest())
	if w.Code != 200 {
		t.Fatalf("capacity leaked: %d", w.Code)
	}
}

func TestUnknownLengthUploadsKeepBodyLimit(t *testing.T) {
	router := routesWithLimit(1)
	for _, tc := range []struct {
		body   string
		status int
	}{
		{validRequest, http.StatusOK},
		{strings.Repeat("x", maxBody+1), http.StatusRequestEntityTooLarge},
		{validRequest, http.StatusOK},
	} {
		r := httptest.NewRequest("POST", "/api/compare", strings.NewReader(tc.body))
		r.ContentLength = -1
		r.TransferEncoding = []string{"chunked"}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("unknown-length upload: got %d want %d", w.Code, tc.status)
		}
	}
}

func TestEarlyRejectionDoesNotSetHTTP2ConnectionHeader(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/compare", strings.NewReader("unused"))
	r.ProtoMajor = 2
	r.ProtoMinor = 0
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, r)
	if w.Code != 415 || w.Header().Get("Connection") != "" {
		t.Fatalf("HTTP/2 rejection: %d %v", w.Code, w.Header())
	}
}
