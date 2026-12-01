package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// tavilyExtractRequest is the JSON body sent to Tavily's /extract endpoint
// (ADR-034). urls is a single string, not an array: this step only ever
// extracts one URL per call.
type tavilyExtractRequest struct {
	URLs         string `json:"urls"`
	ExtractDepth string `json:"extract_depth"`
	Format       string `json:"format"`
}

// tavilyExtractResponse is the relevant subset of Tavily's /extract 200
// response. Per-URL failures also come back as 200, reported in
// FailedResults rather than as an HTTP error.
type tavilyExtractResponse struct {
	Results []struct {
		URL        string `json:"url"`
		RawContent string `json:"raw_content"`
	} `json:"results"`
	FailedResults []struct {
		URL   string `json:"url"`
		Error string `json:"error"`
	} `json:"failed_results"`
}

// tavilyFailedResultDetailMaxChars caps how much of a failed_results error we
// append to the "no content" reason.
const tavilyFailedResultDetailMaxChars = 200

// fetchTavily extracts targetURL's content via Tavily Extract (basic depth,
// ADR-034), the last step of the fallback chain. It returns ("", errSkip)
// when no API key is configured, so the step is never listed among the
// failure reasons and no request is ever made. Never logs or includes the
// API key or request headers in a returned error.
func (s *Scraper) fetchTavily(ctx context.Context, targetURL string) (string, error) {
	if s.tavilyAPIKey == "" {
		return "", errSkip
	}

	reqBody, err := json.Marshal(tavilyExtractRequest{
		URLs:         targetURL,
		ExtractDepth: "basic",
		Format:       "markdown",
	})
	if err != nil {
		return "", fmt.Errorf("encoding tavily request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tavilyBaseURL+"/extract", bytes.NewReader(reqBody))
	if err != nil {
		return "", fmt.Errorf("creating tavily request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.tavilyAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading tavily response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var parsed tavilyExtractResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decoding tavily response: %w", err)
	}

	for _, result := range parsed.Results {
		if result.RawContent != "" {
			return result.RawContent, nil
		}
	}

	if len(parsed.FailedResults) > 0 && parsed.FailedResults[0].Error != "" {
		detail := parsed.FailedResults[0].Error
		if runes := []rune(detail); len(runes) > tavilyFailedResultDetailMaxChars {
			// Truncate on rune boundaries, not bytes: a byte slice could cut
			// a multi-byte UTF-8 character in half and produce an invalid
			// error message.
			detail = string(runes[:tavilyFailedResultDetailMaxChars])
		}
		return "", fmt.Errorf("no content (%s)", detail)
	}

	return "", fmt.Errorf("no content")
}
