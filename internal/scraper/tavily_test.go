package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

// Tests for Tavily Extract as the optional last step of the Scrape Chain
// (ADR-034). Every backend is a local stub; nothing here touches the real
// network.

const (
	tavilyTestKey       = "tk"
	tavilyFailedMessage = "Failed to retrieve content"
	redditBlockText     = "You've been blocked by network security.\n\nTo continue, log in to your Reddit account or use your developer token"
)

// tavilyRequest is the JSON body the Tavily step must send to /extract.
type tavilyRequest struct {
	URLs         string `json:"urls"`
	ExtractDepth string `json:"extract_depth"`
	Format       string `json:"format"`
}

// tavilyResultsJSON builds a Tavily /extract 200 response with one result for
// url carrying rawContent.
func tavilyResultsJSON(t *testing.T, url, rawContent string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"results":        []map[string]any{{"url": url, "raw_content": rawContent, "images": []string{}}},
		"failed_results": []map[string]any{},
		"response_time":  0.5,
		"request_id":     "req-1",
	})
	if err != nil {
		t.Fatalf("marshal Tavily response: %v", err)
	}
	return string(body)
}

// newFailingFreeChain returns a Scraper whose every free step (GitHub, Jina,
// direct, Wayback) fails against local stubs, so the chain reaches Tavily.
// The Tavily base URL points at tavilyURL; the key is left for the caller.
func newFailingFreeChain(t *testing.T, tavilyURL string) *Scraper {
	t.Helper()
	jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetTavilyBaseURL(tavilyURL)
	return sc
}

func TestTavily_SkippedWithoutKey(t *testing.T) {
	tests := []struct {
		name   string
		setKey bool
	}{
		{name: "setter never called", setKey: false},
		{name: "explicit empty key", setKey: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tavily, tavilyCalls := newCountingServer(t, bodyHandler(tavilyResultsJSON(t, chainTarget, realisticArticle)))
			sc := newFailingFreeChain(t, tavily.URL)
			if tt.setKey {
				sc.SetTavilyAPIKey("")
			}

			result, err := sc.Scrape(context.Background(), chainTarget)
			if err == nil {
				t.Fatal("Scrape: expected an error when every free step fails and Tavily is unset, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			if n := tavilyCalls.Load(); n != 0 {
				t.Errorf("Tavily calls = %d, want 0 without a key", n)
			}
			if msg := err.Error(); strings.Contains(msg, "tavily:") {
				t.Errorf("error lists a tavily step reason without a key: %q", msg)
			}
		})
	}
}

func TestTavily_LastResortSuccess(t *testing.T) {
	var gotBody tavilyRequest
	tavily, tavilyCalls := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("Tavily method = %q, want %q", r.Method, http.MethodPost)
		}
		if r.URL.Path != "/extract" {
			t.Errorf("Tavily path = %q, want %q", r.URL.Path, "/extract")
		}
		if got, want := r.Header.Get("Authorization"), "Bearer "+tavilyTestKey; got != want {
			t.Errorf("Tavily Authorization = %q, want %q", got, want)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Tavily Content-Type = %q, want %q", got, "application/json")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read Tavily request body: %v", err)
		}
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("Tavily request body is not the expected JSON object (urls as a single string): %v; body %q", err, raw)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, tavilyResultsJSON(t, chainTarget, realisticArticle))
	})

	sc := newFailingFreeChain(t, tavily.URL)
	sc.SetTavilyAPIKey(tavilyTestKey)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK {
		t.Fatalf("OK = false, want true: %+v", result)
	}
	if result.Source != "tavily" {
		t.Errorf("Source = %q, want %q", result.Source, "tavily")
	}
	if result.Content != realisticArticle {
		t.Errorf("Content = %q, want Tavily's raw_content unchanged", result.Content)
	}
	if n := tavilyCalls.Load(); n != 1 {
		t.Errorf("Tavily calls = %d, want 1", n)
	}
	want := tavilyRequest{URLs: chainTarget, ExtractDepth: "basic", Format: "markdown"}
	if gotBody != want {
		t.Errorf("Tavily request body = %+v, want %+v", gotBody, want)
	}
}

func TestTavily_UsesFirstResultWithContent(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"results": []map[string]any{
			{"url": chainTarget, "raw_content": ""},
			{"url": chainTarget, "raw_content": realisticArticle},
		},
		"failed_results": []map[string]any{},
	})
	if err != nil {
		t.Fatalf("marshal Tavily response: %v", err)
	}
	tavily, _ := newCountingServer(t, bodyHandler(string(body)))

	sc := newFailingFreeChain(t, tavily.URL)
	sc.SetTavilyAPIKey(tavilyTestKey)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK || result.Source != "tavily" {
		t.Fatalf("result = %+v, want OK from source tavily", result)
	}
	if result.Content != realisticArticle {
		t.Errorf("Content = %q, want the first non-empty raw_content", result.Content)
	}
}

// TestTavily_NotCalledWhenEarlierStepSucceeds covers every earlier step
// (jina, direct, wayback) succeeding before Tavily is ever reached.
func TestTavily_NotCalledWhenEarlierStepSucceeds(t *testing.T) {
	tests := []struct {
		name       string
		wantSource string
		wantCalls  int32 // expected calls to wantSource's own step (wayback makes 2: CDX + snapshot)
		// configure wires sc's steps so wantSource succeeds and every step
		// before it fails; it returns the call counter for wantSource's step.
		configure func(t *testing.T, sc *Scraper) *atomic.Int32
	}{
		{
			name:       "jina succeeds",
			wantSource: "jina",
			wantCalls:  1,
			configure: func(t *testing.T, sc *Scraper) *atomic.Int32 {
				jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))
				sc.SetBaseURL(jina.URL + "/")
				withOfflineFallbacks(t, sc)
				return jinaCalls
			},
		},
		{
			name:       "direct succeeds",
			wantSource: "direct",
			wantCalls:  1,
			configure: func(t *testing.T, sc *Scraper) *atomic.Int32 {
				jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
				sc.SetBaseURL(jina.URL + "/")
				withOfflineFallbacks(t, sc)
				direct, directCalls := newDirectStub(t, http.StatusOK, "text/html; charset=utf-8", articleHTML)
				sc.SetDirectClient(direct)
				return directCalls
			},
		},
		{
			name:       "wayback succeeds",
			wantSource: "wayback",
			wantCalls:  2,
			configure: func(t *testing.T, sc *Scraper) *atomic.Int32 {
				jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
				sc.SetBaseURL(jina.URL + "/")
				withOfflineFallbacks(t, sc)
				wayback, waybackCalls := newCountingServer(t, waybackHandler(t, chainTarget, cdxSnapshotJSON, articleHTML))
				sc.SetWaybackBaseURL(wayback.URL)
				return waybackCalls
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tavily, tavilyCalls := newCountingServer(t, bodyHandler(tavilyResultsJSON(t, chainTarget, realisticArticle)))

			sc := New()
			sc.SetTavilyBaseURL(tavily.URL)
			sc.SetTavilyAPIKey(tavilyTestKey)

			stepCalls := tt.configure(t, sc)

			result, err := sc.Scrape(context.Background(), chainTarget)
			if err != nil {
				t.Fatalf("Scrape: %v", err)
			}
			if !result.OK {
				t.Fatalf("OK = false, want true: %+v", result)
			}
			if result.Source != tt.wantSource {
				t.Errorf("Source = %q, want %q", result.Source, tt.wantSource)
			}
			if n := stepCalls.Load(); n != tt.wantCalls {
				t.Errorf("%s calls = %d, want %d", tt.wantSource, n, tt.wantCalls)
			}
			if n := tavilyCalls.Load(); n != 0 {
				t.Errorf("Tavily calls = %d, want 0 when an earlier step (%s) succeeded", n, tt.wantSource)
			}
		})
	}
}

func TestTavily_HTTPErrorIsStepReason(t *testing.T) {
	const secret = "tvly-secret-key-123"

	tests := []struct {
		name   string
		status int
	}{
		{name: "bad key", status: http.StatusUnauthorized},
		{name: "rate limited", status: http.StatusTooManyRequests},
		{name: "plan limit", status: 432},
		{name: "usage limit", status: 433},
		{name: "server error", status: http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tavily, tavilyCalls := newCountingServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, `{"detail":{"error":"Unauthorized: missing or invalid API key."}}`)
			})

			sc := newFailingFreeChain(t, tavily.URL)
			sc.SetTavilyAPIKey(secret)

			result, err := sc.Scrape(context.Background(), chainTarget)
			if err == nil {
				t.Fatal("Scrape: expected an error, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			if n := tavilyCalls.Load(); n != 1 {
				t.Errorf("Tavily calls = %d, want 1", n)
			}
			msg := err.Error()
			wantReason := fmt.Sprintf("tavily: HTTP %d", tt.status)
			if !strings.Contains(msg, wantReason) {
				t.Errorf("error does not contain %q: %q", wantReason, msg)
			}
			if strings.Contains(msg, secret) {
				t.Errorf("error leaks the Tavily API key: %q", msg)
			}
			if strings.Contains(msg, "Bearer") || strings.Contains(msg, "Authorization") {
				t.Errorf("error leaks request headers: %q", msg)
			}
			// Tavily is the last step: its reason follows every free step's.
			wi, ti := strings.Index(msg, "wayback:"), strings.Index(msg, "tavily:")
			if wi < 0 || ti < wi {
				t.Errorf("tavily reason not listed after wayback (wayback=%d tavily=%d): %q", wi, ti, msg)
			}
		})
	}
}

func TestTavily_FailedResults(t *testing.T) {
	longError := strings.Repeat("x", 500)
	multiByteError := strings.Repeat("é", 150) // 150 runes, 300 bytes: over the 200-byte mark but under the 200-rune cap.

	tests := []struct {
		name          string
		response      map[string]any
		wantReason    string
		wantValidUTF8 bool // when true, assert err.Error() is valid UTF-8
	}{
		{
			name: "only in failed_results",
			response: map[string]any{
				"results":        []map[string]any{},
				"failed_results": []map[string]any{{"url": chainTarget, "error": tavilyFailedMessage}},
			},
			wantReason: "tavily: no content (" + tavilyFailedMessage + ")",
		},
		{
			name: "empty results and no failed_results",
			response: map[string]any{
				"results":        []map[string]any{},
				"failed_results": []map[string]any{},
			},
			wantReason: "tavily: no content",
		},
		{
			name: "result with empty raw_content",
			response: map[string]any{
				"results":        []map[string]any{{"url": chainTarget, "raw_content": ""}},
				"failed_results": []map[string]any{},
			},
			wantReason: "tavily: no content",
		},
		{
			name: "long failed_results error is truncated to exactly 200 chars",
			response: map[string]any{
				"results":        []map[string]any{},
				"failed_results": []map[string]any{{"url": chainTarget, "error": longError}},
			},
			wantReason: "tavily: no content (" + strings.Repeat("x", 200) + ")",
		},
		{
			name: "multi-byte failed_results error is truncated on a rune boundary",
			response: map[string]any{
				"results":        []map[string]any{},
				"failed_results": []map[string]any{{"url": chainTarget, "error": multiByteError}},
			},
			wantReason:    "tavily: no content (" + multiByteError + ")",
			wantValidUTF8: true,
		},
		{
			name: "failed_results entry with an empty error has no parenthetical",
			response: map[string]any{
				"results":        []map[string]any{},
				"failed_results": []map[string]any{{"url": chainTarget, "error": ""}},
			},
			wantReason: "tavily: no content",
		},
		{
			// 3-byte runes, well over both the 200-byte and 200-rune marks: this
			// is the case a regression to utf8.RuneCountInString-gated byte
			// slicing (instead of slicing []rune) would still pass.
			name: "multi-byte failed_results error over 200 runes is truncated to exactly 200 runes",
			response: map[string]any{
				"results":        []map[string]any{},
				"failed_results": []map[string]any{{"url": chainTarget, "error": strings.Repeat("€", 250)}},
			},
			wantReason:    "tavily: no content (" + strings.Repeat("€", 200) + ")",
			wantValidUTF8: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(tt.response)
			if err != nil {
				t.Fatalf("marshal Tavily response: %v", err)
			}
			tavily, tavilyCalls := newCountingServer(t, bodyHandler(string(body)))

			sc := newFailingFreeChain(t, tavily.URL)
			sc.SetTavilyAPIKey(tavilyTestKey)

			result, err := sc.Scrape(context.Background(), chainTarget)
			if err == nil {
				t.Fatal("Scrape: expected an error, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			if n := tavilyCalls.Load(); n != 1 {
				t.Errorf("Tavily calls = %d, want 1", n)
			}
			msg := err.Error()
			// HasSuffix, not Contains: tavily is the chain's last step, so its
			// reason is always the message's exact tail. Contains would let
			// "tavily: no content ()" (a regressed empty parenthetical) pass
			// the "no parenthetical" cases.
			if !strings.HasSuffix(msg, tt.wantReason) {
				t.Errorf("error does not end with %q: %q", tt.wantReason, msg)
			}
			if strings.Contains(msg, strings.Repeat("x", 201)) {
				t.Errorf("failed_results error not truncated to 200 chars: %q", msg)
			}
			if tt.wantValidUTF8 && !utf8.ValidString(msg) {
				t.Errorf("error message is not valid UTF-8: %q", msg)
			}
		})
	}
}

// TestTavily_ValidResultWinsOverFailedResults locks in that a response
// carrying both a usable result and a failed_results entry still succeeds
// using the valid result — the code already checks Results before
// FailedResults, but nothing exercised that ordering together.
func TestTavily_ValidResultWinsOverFailedResults(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"results":        []map[string]any{{"url": chainTarget, "raw_content": realisticArticle}},
		"failed_results": []map[string]any{{"url": chainTarget, "error": tavilyFailedMessage}},
	})
	if err != nil {
		t.Fatalf("marshal Tavily response: %v", err)
	}
	tavily, tavilyCalls := newCountingServer(t, bodyHandler(string(body)))

	sc := newFailingFreeChain(t, tavily.URL)
	sc.SetTavilyAPIKey(tavilyTestKey)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK || result.Source != "tavily" {
		t.Fatalf("result = %+v, want OK from source tavily", result)
	}
	if result.Content != realisticArticle {
		t.Errorf("Content = %q, want the valid result's raw_content despite a failed_results entry", result.Content)
	}
	if n := tavilyCalls.Load(); n != 1 {
		t.Errorf("Tavily calls = %d, want 1", n)
	}
}

func TestTavily_JunkContentRejected(t *testing.T) {
	tests := []struct {
		name       string
		rawContent string
	}{
		{name: "reddit block page", rawContent: redditBlockText},
		{name: "reddit block page padded above the length floor", rawContent: padTo(redditBlockText, 400)},
		{name: "short stub", rawContent: "# Title\n\nshort"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tavily, tavilyCalls := newCountingServer(t, bodyHandler(tavilyResultsJSON(t, chainTarget, tt.rawContent)))

			sc := newFailingFreeChain(t, tavily.URL)
			sc.SetTavilyAPIKey(tavilyTestKey)

			result, err := sc.Scrape(context.Background(), chainTarget)
			if err == nil {
				t.Fatal("Scrape: expected an error for junk Tavily content, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			if n := tavilyCalls.Load(); n != 1 {
				t.Errorf("Tavily calls = %d, want 1", n)
			}
			if msg := err.Error(); !strings.Contains(msg, "tavily:") {
				t.Errorf("error does not list the tavily step reason: %q", msg)
			}
		})
	}
}

// TestTavily_NotCalledAfterCancelledContext cancels the context from inside
// the Wayback step's handler — the step immediately before Tavily in the
// chain — so cancellation happens mid-chain, right before Tavily would run,
// rather than before Scrape even starts. It also pins down which error comes
// back: per chain.go's documented contract, a canceled/timed-out context
// returns bare ctx.Err(), never wrapped in ErrScrapeFailed, so shutdown isn't
// counted as a scrape failure.
func TestTavily_NotCalledAfterCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
	wayback, waybackCalls := newCountingServer(t, func(_ http.ResponseWriter, r *http.Request) {
		// Shutdown arrives while the Wayback CDX query is in flight, right
		// before Tavily would run; hang until the client gives up.
		cancel()
		<-r.Context().Done()
	})
	tavily, tavilyCalls := newCountingServer(t, bodyHandler(tavilyResultsJSON(t, chainTarget, realisticArticle)))

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetTavilyBaseURL(tavily.URL)
	sc.SetTavilyAPIKey(tavilyTestKey)

	result, err := sc.Scrape(ctx, chainTarget)
	if err == nil {
		t.Fatal("Scrape: expected an error with a cancelled context, got nil")
	}
	if result != nil && result.OK {
		t.Errorf("result = %+v, want not OK", result)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false; err = %v", err)
	}
	if errors.Is(err, ErrScrapeFailed) {
		t.Errorf("err wraps ErrScrapeFailed, want bare ctx.Err() for a cancelled context: %v", err)
	}
	if n := waybackCalls.Load(); n != 1 {
		t.Errorf("Wayback calls = %d, want 1 (cancellation happens mid-chain, during this step)", n)
	}
	if n := tavilyCalls.Load(); n != 0 {
		t.Errorf("Tavily calls = %d, want 0 after a cancelled context", n)
	}
}

// TestTavily_TransportErrorIsStepReason covers fetchTavily's s.httpClient.Do
// error path (an unreachable Tavily endpoint) — the path most likely to leak
// a URL containing the API key if that ever regresses.
func TestTavily_TransportErrorIsStepReason(t *testing.T) {
	const secret = "tvly-secret-unreachable"

	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close() // closed immediately: connecting to it fails without touching the network

	sc := newFailingFreeChain(t, dead.URL)
	sc.SetTavilyAPIKey(secret)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err == nil {
		t.Fatal("Scrape: expected an error, got nil")
	}
	if result == nil || result.OK {
		t.Fatalf("result = %+v, want non-nil with OK=false", result)
	}
	if !errors.Is(err, ErrScrapeFailed) {
		t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "tavily:") {
		t.Errorf("error does not list the tavily step reason: %q", msg)
	}
	if strings.Contains(msg, secret) {
		t.Errorf("error leaks the Tavily API key: %q", msg)
	}
	if strings.Contains(msg, "Bearer") || strings.Contains(msg, "Authorization") {
		t.Errorf("error leaks request headers: %q", msg)
	}
}

// TestTavily_DecodeErrorIsStepReason covers fetchTavily's JSON-decode-error
// path: a 200 response whose body isn't JSON at all (e.g. an HTML
// captive-portal page), which has no coverage otherwise.
func TestTavily_DecodeErrorIsStepReason(t *testing.T) {
	tavily, tavilyCalls := newCountingServer(t, bodyHandler("<html>not json</html>"))

	sc := newFailingFreeChain(t, tavily.URL)
	sc.SetTavilyAPIKey(tavilyTestKey)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err == nil {
		t.Fatal("Scrape: expected an error, got nil")
	}
	if result == nil || result.OK {
		t.Fatalf("result = %+v, want non-nil with OK=false", result)
	}
	if !errors.Is(err, ErrScrapeFailed) {
		t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
	}
	if n := tavilyCalls.Load(); n != 1 {
		t.Errorf("Tavily calls = %d, want 1", n)
	}
	msg := err.Error()
	if !strings.Contains(msg, "tavily:") || !strings.Contains(msg, "decoding tavily response") {
		t.Errorf("error does not contain the decode-error reason: %q", msg)
	}
}
