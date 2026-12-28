package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const validRequest = `{"before":{"flagKey":"checkout-ui","cohortVersion":"v1","basisPoints":0},"after":{"flagKey":"checkout-ui","cohortVersion":"v1","basisPoints":10000},"subjects":[{"id":"demo-1","region":"north","tier":"pro"}]}`

func call(t *testing.T, method, path, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res := httptest.NewRecorder()
	routes().ServeHTTP(res, req)
	if res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("no-store missing")
	}
	return res
}

func TestAPI(t *testing.T) {
	res := call(t, "POST", "/api/compare", "application/json", validRequest)
	var out report
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.Summary.NewlyEnabled != 1 || len(out.Segments) != 12 || out.Segments[1].Summary.NewlyEnabled != 1 || out.Rows[0].Before.Enabled || !out.Rows[0].After.Enabled {
		t.Fatalf("bad compare: %d %s", res.Code, res.Body)
	}
	for _, x := range []struct {
		method, path, contentType, body string
		status                          int
	}{
		{"GET", "/api/compare", "", "", 405},
		{"POST", "/api/compare", "text/plain", validRequest, 415},
		{"POST", "/api/compare", "application/json", strings.Repeat("x", maxBody+1), 413},
		{"POST", "/api/compare", "application/json", validRequest + " {}", 400},
		{"POST", "/api/compare", "application/json", strings.Replace(validRequest, `"basisPoints":0`, `"basisPoints":0,"BasisPoints":1`, 1), 400},
		{"POST", "/api/compare", "application/json", strings.Replace(validRequest, `"basisPoints":0`, `"basisPoints":1.5`, 1), 400},
		{"POST", "/api/compare", "application/json", strings.Replace(validRequest, `"basisPoints":0`, `"basisPoints":null`, 1), 400},
		{"POST", "/api/compare", "application/json", strings.Replace(validRequest, `"id":"demo-1"`, `"id":"demo-1","id":"demo-2"`, 1), 400},
		{"POST", "/api/compare", "application/json", strings.Replace(validRequest, `"region":"north"`, `"region":"north","extra":"not allowed"`, 1), 400},
		{"POST", "/api/compare", "application/json", strings.Repeat("[", 20) + strings.Repeat("]", 20), 400},
		{"GET", "/missing", "", "", 404},
		{"GET", "/healthz", "", "", 200},
		{"POST", "/healthz", "", "", 405},
	} {
		res := call(t, x.method, x.path, x.contentType, x.body)
		if res.Code != x.status {
			t.Fatalf("%s %s got %d want %d; %s", x.method, x.path, res.Code, x.status, res.Body)
		}
	}
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		res := call(t, "GET", path, "", "")
		if res.Code != http.StatusOK || res.Body.Len() == 0 || !strings.Contains(res.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatal("missing asset or hardening")
		}
	}
	if !bytes.Contains(call(t, "GET", "/", "", "").Body.Bytes(), []byte("compare-form")) {
		t.Fatal("UI missing")
	}
}
