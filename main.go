package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

//go:embed web/index.html web/app.js web/style.css
var assets embed.FS

const maxBody = 128 << 10
const maxConcurrentComparisons = 8

// Review the token stream before decoding typed fields: Go's default JSON
// decoder accepts duplicate keys and case-insensitive aliases. Neither is a
// useful ambiguity in a configuration simulator. Also bound nesting early.
func uniqueJSONKeys(d *json.Decoder, depth int) error {
	if depth > 12 {
		return errors.New("JSON nesting too deep")
	}
	tok, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := k.(string)
			if !ok {
				return errors.New("expected key")
			}
			key = strings.ToLower(key)
			if seen[key] {
				return errors.New("duplicate key")
			}
			seen[key] = true
			if err := uniqueJSONKeys(d, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err := uniqueJSONKeys(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected delimiter")
	}
	_, err = d.Token()
	return err
}

func parseInput(raw []byte) (compareInput, error) {
	var input compareInput
	scan := json.NewDecoder(bytes.NewReader(raw))
	scan.UseNumber()
	if err := uniqueJSONKeys(scan, 0); err != nil {
		return input, errors.New("invalid JSON, duplicate fields or excessive nesting")
	}
	if _, err := scan.Token(); err != io.EOF {
		return input, errors.New("send exactly one JSON object")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil {
		return input, errors.New("invalid compare request shape or value type")
	}
	return input, nil
}

func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Reject before consuming the upload. HTTP/1 normally drains unread small
// bodies both before writing a response and when the request finishes. A
// response Connection: close header prevents the former, but not the latter.
// Expire only the read deadline on this non-reusable connection; leave writes
// and admitted uploads alone. HTTP/2 uses independent streams instead.
func rejectUnreadComparison(w http.ResponseWriter, r *http.Request, status int, message string) {
	if r.ProtoMajor == 1 && (r.ContentLength != 0 || status == http.StatusServiceUnavailable) {
		w.Header().Set("Connection", "close")
		if r.ContentLength != 0 {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		}
	}
	jsonResponse(w, status, map[string]string{"error": message})
}

func apiCompare(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		rejectUnreadComparison(w, r, http.StatusMethodNotAllowed, "Use POST")
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		rejectUnreadComparison(w, r, http.StatusUnsupportedMediaType, "Use application/json")
		return
	}
	if r.ContentLength > maxBody {
		rejectUnreadComparison(w, r, http.StatusRequestEntityTooLarge, "Request must be at most 128 KiB")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			jsonResponse(w, 413, map[string]string{"error": "Request must be at most 128 KiB"})
			return
		}
		jsonResponse(w, 400, map[string]string{"error": "Could not read request"})
		return
	}
	in, err := parseInput(raw)
	if err == nil {
		var out report
		out, err = compare(in)
		if err == nil {
			jsonResponse(w, 200, out)
			return
		}
	}
	jsonResponse(w, 400, map[string]string{"error": err.Error()})
}

// Limit active comparisons before reading request bodies. A nonblocking decision
// keeps overloaded clients from acquiring an unbounded queue inside the process.
// The capacity is per replica, not a distributed rate limit.
func limitComparisons(next http.Handler, capacity int) http.Handler {
	slots := make(chan struct{}, capacity)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			w.Header().Set("Retry-After", "1")
			rejectUnreadComparison(w, r, http.StatusServiceUnavailable, "Comparison service is busy; retry shortly.")
		}
	})
}

func routes() http.Handler {
	return routesWithLimit(maxConcurrentComparisons)
}

func routesWithLimit(capacity int) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/compare", limitComparisons(http.HandlerFunc(apiCompare), capacity))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", 405)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if r.Method == "GET" {
			_, _ = io.WriteString(w, "ok\n")
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", 405)
			return
		}
		var file, contentType string
		switch r.URL.Path {
		case "/":
			file, contentType = "index.html", "text/html; charset=utf-8"
		case "/app.js":
			file, contentType = "app.js", "text/javascript; charset=utf-8"
		case "/style.css":
			file, contentType = "style.css", "text/css; charset=utf-8"
		default:
			http.NotFound(w, r)
			return
		}
		raw, err := assets.ReadFile("web/" + file)
		if err != nil {
			http.Error(w, "Asset unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", fmt.Sprint(len(raw)))
		if r.Method == "GET" {
			_, _ = w.Write(raw)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
func main() {
	host := flag.String("host", env("HOST", "127.0.0.1"), "listen host")
	port := flag.String("port", env("PORT", "8080"), "listen port")
	flag.Parse()
	server := &http.Server{Addr: net.JoinHostPort(*host, *port), Handler: routes(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	log.Print("RolloutLab listening on ", server.Addr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serveUntilCanceled(ctx, server, server.ListenAndServe, 20*time.Second); err != nil {
		log.Fatal(err)
	}
}
