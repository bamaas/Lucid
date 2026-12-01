package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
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

func TestTavily_NotCalledWhenEarlierStepSucceeds(t *testing.T) {
	jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))
	tavily, tavilyCalls := newCountingServer(t, bodyHandler(tavilyResultsJSON(t, chainTarget, realisticArticle)))

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetTavilyBaseURL(tavily.URL)
	sc.SetTavilyAPIKey(tavilyTestKey)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK {
		t.Fatalf("OK = false, want true: %+v", result)
	}
	if result.Source != "jina" {
		t.Errorf("Source = %q, want %q", result.Source, "jina")
	}
	if n := jinaCalls.Load(); n != 1 {
		t.Errorf("Jina calls = %d, want 1", n)
	}
	if n := tavilyCalls.Load(); n != 0 {
		t.Errorf("Tavily calls = %d, want 0 when an earlier step succeeded", n)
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

	tests := []struct {
		name       string
		response   map[string]any
		wantReason string
		maxDetail  int // when > 0, the failed_results error in the message is at most this long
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
			name: "long failed_results error is truncated",
			response: map[string]any{
				"results":        []map[string]any{},
				"failed_results": []map[string]any{{"url": chainTarget, "error": longError}},
			},
			wantReason: "tavily: no content",
			maxDetail:  200,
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
			if !strings.Contains(msg, tt.wantReason) {
				t.Errorf("error does not contain %q: %q", tt.wantReason, msg)
			}
			if tt.maxDetail > 0 {
				if strings.Contains(msg, strings.Repeat("x", tt.maxDetail+1)) {
					t.Errorf("failed_results error not truncated to %d chars: %q", tt.maxDetail, msg)
				}
				if !strings.Contains(msg, strings.Repeat("x", 50)) {
					t.Errorf("failed_results error missing from the reason: %q", msg)
				}
			}
		})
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

func TestTavily_NotCalledAfterCancelledContext(t *testing.T) {
	tavily, tavilyCalls := newCountingServer(t, bodyHandler(tavilyResultsJSON(t, chainTarget, realisticArticle)))
	sc := newFailingFreeChain(t, tavily.URL)
	sc.SetTavilyAPIKey(tavilyTestKey)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := sc.Scrape(ctx, chainTarget)
	if err == nil {
		t.Fatal("Scrape: expected an error with a cancelled context, got nil")
	}
	if result != nil && result.OK {
		t.Errorf("result = %+v, want not OK", result)
	}
	if n := tavilyCalls.Load(); n != 0 {
		t.Errorf("Tavily calls = %d, want 0 after a cancelled context", n)
	}
}
