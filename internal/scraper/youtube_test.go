package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestIsYouTubeURL(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		// Positive cases
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", true},
		{"https://youtube.com/watch?v=dQw4w9WgXcQ", true},
		{"https://m.youtube.com/watch?v=dQw4w9WgXcQ", true},
		{"https://youtu.be/dQw4w9WgXcQ", true},
		{"https://www.youtube.com/shorts/abc123", true},
		{"http://youtube.com/watch?v=abc", true},
		{"https://youtube.com/watch?v=abc&list=PLxyz", true},

		// Negative cases
		{"https://www.youtube.com/", false},
		{"https://www.youtube.com/channel/UCxyz", false},
		{"https://www.youtube.com/playlist?list=PLxyz", false},
		{"https://youtu.be/", false},
		{"https://example.com/watch?v=abc", false},
		{"https://notyoutube.com/watch?v=abc", false},
		{"not a url", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			got := IsYouTubeURL(tt.url)
			if got != tt.want {
				t.Errorf("IsYouTubeURL(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

func TestFetchTranscript_Sync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("text") != "true" {
			t.Error("expected text=true query param")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(transcriptResponse{
			Content: "Hello world transcript",
			Lang:    "en",
		})
	}))
	defer srv.Close()

	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(srv.URL)

	result, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=abc123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.OK {
		t.Fatal("expected OK=true")
	}
	if result.Content != "Hello world transcript" {
		t.Errorf("got content %q, want %q", result.Content, "Hello world transcript")
	}
}

func TestFetchTranscript_Async(t *testing.T) {
	var pollCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Initial request returns 202 with jobId
		if r.URL.Path == "/v1/transcript" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-123"})
			return
		}

		// Poll endpoint
		if r.URL.Path == "/v1/transcript/job-123" {
			count := pollCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if count < 3 {
				_ = json.NewEncoder(w).Encode(jobResult{Status: "active"})
			} else {
				_ = json.NewEncoder(w).Encode(jobResult{
					Status:  "completed",
					Content: "Async transcript content",
					Lang:    "en",
				})
			}
			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(srv.URL)

	result, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=long-video")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.OK {
		t.Fatal("expected OK=true")
	}
	if result.Content != "Async transcript content" {
		t.Errorf("got content %q, want %q", result.Content, "Async transcript content")
	}
	if pollCount.Load() != 3 {
		t.Errorf("expected 3 poll attempts, got %d", pollCount.Load())
	}
}

func TestFetchTranscript_AsyncFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/transcript" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-fail"})
			return
		}

		if r.URL.Path == "/v1/transcript/job-fail" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(jobResult{
				Status: "failed",
				Error: &struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				}{Code: "processing-error", Message: "could not process video"},
			})
			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(srv.URL)

	result, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=fail")
	if err == nil {
		t.Fatal("expected error")
	}
	if result.OK {
		t.Fatal("expected OK=false")
	}
}

func TestFetchTranscript_TranscriptUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(206)
		_, _ = fmt.Fprint(w, `{"error":{"code":"transcript-unavailable","message":"no transcript"}}`)
	}))
	defer srv.Close()

	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(srv.URL)

	result, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=notranscript")
	if err == nil {
		t.Fatal("expected error")
	}
	if result.OK {
		t.Fatal("expected OK=false")
	}
}

func TestFetchTranscript_Unauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"error":{"code":"unauthorized","message":"invalid key"}}`)
	}))
	defer srv.Close()

	yt := NewYouTubeClient("bad-key")
	yt.SetBaseURL(srv.URL)

	result, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=abc")
	if err == nil {
		t.Fatal("expected error")
	}
	if result.OK {
		t.Fatal("expected OK=false")
	}
}

func TestScrape_RoutesToYouTube(t *testing.T) {
	ytSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(transcriptResponse{
			Content: "youtube transcript",
			Lang:    "en",
		})
	}))
	defer ytSrv.Close()

	sc := New()
	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(ytSrv.URL)
	sc.SetYouTubeClient(yt)

	result, err := sc.Scrape(context.Background(), "https://www.youtube.com/watch?v=abc123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Content != "youtube transcript" {
		t.Errorf("got content %q, want %q", result.Content, "youtube transcript")
	}
}

// youtubePageMarkdown and articleContent are padded past the 200-char
// content-check minimum (ADR-032) while keeping their original heading so
// assertions on the heading text still hold.
const youtubePageMarkdown = "# YouTube page markdown\n\n" +
	"This is the HTML page Jina would return for a YouTube watch URL when no " +
	"Supadata client is configured, long enough to clear the minimum content " +
	"length check used to detect stub-like scrape results."

const articleContent = "# Article content\n\n" +
	"This is a long enough paragraph of real prose to clear the minimum " +
	"content length check used to detect stub-like scrape results, so this " +
	"test exercises the normal Jina path rather than the junk-content rule."

func TestScrape_YouTubeWithoutClient(t *testing.T) {
	jinaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, youtubePageMarkdown)
	}))
	defer jinaSrv.Close()

	sc := New()
	sc.SetBaseURL(jinaSrv.URL + "/")
	withOfflineFallbacks(t, sc)

	result, err := sc.Scrape(context.Background(), "https://www.youtube.com/watch?v=abc123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Source != "jina" {
		t.Errorf("Source = %q, want %q", result.Source, "jina")
	}
	if result.Content != youtubePageMarkdown {
		t.Errorf("got content %q, want jina fallback", result.Content)
	}
}

func TestScrape_NonYouTubeUsesJina(t *testing.T) {
	jinaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, articleContent)
	}))
	defer jinaSrv.Close()

	ytSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("YouTube client should not be called for non-YouTube URL")
	}))
	defer ytSrv.Close()

	sc := New()
	sc.SetBaseURL(jinaSrv.URL + "/")
	withOfflineFallbacks(t, sc)
	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(ytSrv.URL)
	sc.SetYouTubeClient(yt)

	result, err := sc.Scrape(context.Background(), "https://example.com/article")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Source != "jina" {
		t.Errorf("Source = %q, want %q", result.Source, "jina")
	}
	if result.Content != articleContent {
		t.Errorf("got content %q, want jina content", result.Content)
	}
}

// TestFetchTranscript_Lang verifies the preferred transcript language is sent
// as `lang` only when set: videos with auto-translated tracks otherwise come
// back in whichever language Supadata lists first.
func TestFetchTranscript_Lang(t *testing.T) {
	tests := []struct {
		name     string
		lang     string
		wantLang string
		wantSet  bool
	}{
		{name: "no preference omits lang", lang: "", wantSet: false},
		{name: "preference is sent", lang: "en", wantLang: "en", wantSet: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotLang string
			var gotSet bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotLang = r.URL.Query().Get("lang")
				_, gotSet = r.URL.Query()["lang"]
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(transcriptResponse{Content: "transcript", Lang: "en"})
			}))
			defer srv.Close()

			yt := NewYouTubeClient("test-key")
			yt.SetBaseURL(srv.URL)
			yt.SetLang(tt.lang)

			if _, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=abc123"); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotSet != tt.wantSet || gotLang != tt.wantLang {
				t.Errorf("lang query = %q (present=%v), want %q (present=%v)", gotLang, gotSet, tt.wantLang, tt.wantSet)
			}
		})
	}
}

// TestIssue115_SupadataFailuresWrapErrScrapeFailed pins ADR-032: every
// Supadata failure path, including an empty transcript, wraps
// ErrScrapeFailed so cmd/main.go counts it as a scrape attempt rather than
// writing a stub page.
func TestIssue115_SupadataFailuresWrapErrScrapeFailed(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "500",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
		{
			name: "206 transcript unavailable",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(206)
				_, _ = fmt.Fprint(w, `{"error":{"code":"transcript-unavailable","message":"no transcript"}}`)
			},
		},
		{
			name: "failed job",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/transcript" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-fail"})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(jobResult{Status: "failed"})
			},
		},
		{
			// Covers pollJob's completed-branch empty-transcript check,
			// distinct from the synchronous "empty transcript" case above.
			name: "completed job with empty transcript",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/transcript" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-empty"})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(jobResult{Status: "completed", Content: ""})
			},
		},
		{
			name: "empty transcript",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(transcriptResponse{Content: "", Lang: "en"})
			},
		},
		{
			name: "whitespace-only transcript",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(transcriptResponse{Content: "   \n  ", Lang: "en"})
			},
		},
		{
			name: "200 with malformed JSON body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprint(w, "{not valid json")
			},
		},
		{
			name: "202 with malformed JSON body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusAccepted)
				_, _ = fmt.Fprint(w, "{not valid json")
			},
		},
		{
			name: "202 missing jobId",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(asyncResponse{JobID: ""})
			},
		},
		{
			// Non-transient: a single 404 on the poll endpoint is returned
			// immediately, not retried.
			name: "poll returning 404",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/transcript" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-poll-404"})
					return
				}
				w.WriteHeader(http.StatusNotFound)
			},
		},
		{
			// Transient (5xx) poll errors are tolerated up to
			// maxTransientErrors (3); the 4th in a row exhausts the
			// allowance and the job is reported as failed.
			name: "poll exhausts transient-error retries",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/transcript" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-poll-transient"})
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
		{
			name: "poll returning malformed JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/transcript" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-poll-badjson"})
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprint(w, "{not valid json")
			},
		},
		{
			name: "poll returning unknown job status",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/transcript" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(asyncResponse{JobID: "job-poll-unknown-status"})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(jobResult{Status: "mysterious-status"})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			yt := NewYouTubeClient("test-key")
			yt.SetBaseURL(srv.URL)

			result, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=abc123")
			if err == nil {
				t.Fatal("expected error")
			}
			if result == nil || result.OK {
				t.Fatalf("expected OK=false, got %+v", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
		})
	}
}

// TestFetchTranscript_ShortTranscriptIsOK pins that YouTube transcripts have
// no length minimum beyond non-empty: a short video legitimately has a short
// transcript (ADR-032), unlike the 200-char rule applied to Jina web pages.
func TestFetchTranscript_ShortTranscriptIsOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(transcriptResponse{Content: "youtube transcript", Lang: "en"})
	}))
	defer srv.Close()

	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(srv.URL)

	result, err := yt.FetchTranscript(context.Background(), "https://www.youtube.com/watch?v=short")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.OK {
		t.Fatal("expected OK=true for a short but non-empty transcript")
	}
	if result.Content != "youtube transcript" {
		t.Errorf("got content %q, want %q", result.Content, "youtube transcript")
	}
}
