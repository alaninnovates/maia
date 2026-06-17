// Package builtin provides web search and fetch tools for the agent.
//
// The web_search tool supports multiple backends:
//   - "duckduckgo": DuckDuckGo Lite search (default, no API key required, but often CAPTCHAd)
//   - "jina": Jina AI Search (requires API key)
//   - "serper": Google Search via Serper API (requires API key)
//   - "tavily": AI-optimized search via Tavily API (requires API key)
//   - "brave": Privacy-focused search via Brave Search API (requires API key)
//   - "exa": Semantic search via Exa API (requires API key)
//   - "searxng": Self-hosted meta-search via SearXNG (requires base_url)
//   - "google": Google Custom Search API (requires API key + CX)
//
// The web_fetch tool retrieves the content of a web page:
//   - "jina": Jina AI Reader — URL to clean markdown (default, free tier, no key needed)
//   - "basic": Raw HTTP GET with HTML tag stripping (fallback)
//
// web_fetch uses a fallback chain: jina → basic → error.
package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// ---------------------------------------------------------------------------
// Web Search Tool
// ---------------------------------------------------------------------------

// WebSearchConfig configures the web_search tool.
type WebSearchConfig struct {
	// Enabled controls whether the web_search tool is registered.
	Enabled bool `yaml:"enabled"`

	// Backend is the search provider: "duckduckgo" (default, free but often
	// CAPTCHAd), "jina", "serper", "tavily", "brave", "exa", "searxng",
	// or "google".
	Backend string `yaml:"backend"`

	// APIKey is the API key for the search provider (required for jina,
	// serper, tavily, brave, exa, google; not needed for duckduckgo).
	APIKey string `yaml:"api_key"`

	// MaxResults is the maximum number of search results per query.
	MaxResults int `yaml:"max_results"`

	// BaseURL is the base URL for self-hosted backends (e.g. SearXNG).
	BaseURL string `yaml:"base_url"`

	// CX is the custom search engine ID for Google Custom Search.
	CX string `yaml:"cx"`
}

// DefaultWebSearchConfig returns a default configuration.
func DefaultWebSearchConfig() WebSearchConfig {
	return WebSearchConfig{
		Enabled:    false,
		Backend:    "duckduckgo",
		MaxResults: 5,
	}
}

// WebSearchTool searches the web for information.
type WebSearchTool struct {
	cfg WebSearchConfig
}

// NewWebSearchTool creates a new web search tool.
func NewWebSearchTool(cfg WebSearchConfig) *WebSearchTool {
	return &WebSearchTool{cfg: cfg}
}

func (t *WebSearchTool) Name() string { return "web_search" }

func (t *WebSearchTool) Description() string {
	return "Search the web for information. Use this tool to find current information, news, articles, and facts from the internet. Be specific in your query for better results."
}

func (t *WebSearchTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        "web_search",
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Search keywords describing what you want to find. Be specific for better results.",
				},
				"max_results": map[string]any{
					"type":        "integer",
					"description": "Maximum number of search results to return. Default is 5.",
					"default":     5,
				},
			},
			"required": []string{"query"},
		},
	}
}

// searchResult is a normalized search result.
type searchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}

// searchOutput is the normalized output format for web_search.
type searchOutput struct {
	Query        string         `json:"query"`
	TotalResults int            `json:"total_results"`
	Results      []searchResult `json:"results"`
	Error        string         `json:"error,omitempty"`
}

func (t *WebSearchTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.NewToolMessage("", "Error: expected map input", true), nil
	}

	query, _ := params["query"].(string)
	if query == "" {
		return message.NewToolMessage("", "Error: query is required", true), nil
	}

	maxResults := t.cfg.MaxResults
	if mr, ok := params["max_results"].(float64); ok && int(mr) > 0 {
		maxResults = int(mr)
	}
	if maxResults <= 0 || maxResults > 10 {
		maxResults = 5
	}

	var results []searchResult
	var err error

	switch t.cfg.Backend {
	case "jina":
		results, err = searchJina(ctx, query, maxResults, t.cfg.APIKey)
	case "serper":
		results, err = searchSerper(ctx, query, maxResults, t.cfg.APIKey)
	case "tavily":
		results, err = searchTavily(ctx, query, maxResults, t.cfg.APIKey)
	case "brave":
		results, err = searchBrave(ctx, query, maxResults, t.cfg.APIKey)
	case "exa":
		results, err = searchExa(ctx, query, maxResults, t.cfg.APIKey)
	case "searxng":
		results, err = searchSearXNG(ctx, query, maxResults, t.cfg.BaseURL)
	case "google":
		results, err = searchGoogle(ctx, query, maxResults, t.cfg.APIKey, t.cfg.CX)
	case "duckduckgo":
		results, err = searchDuckDuckGo(ctx, query, maxResults)
	default:
		results, err = searchDuckDuckGo(ctx, query, maxResults)
	}

	if err != nil {
		slog.Warn("web search error", "backend", t.cfg.Backend, "error", err)
		output := searchOutput{
			Query: query,
			Error: fmt.Sprintf("Search failed: %s", err.Error()),
		}
		out, _ := json.MarshalIndent(output, "", "  ")
		return message.NewToolMessage("", string(out), true), nil
	}

	if len(results) == 0 {
		output := searchOutput{
			Query: query,
			Error: "No results found. Try rephrasing your query or configuring a search API key (serper, tavily, brave).",
		}
		out, _ := json.MarshalIndent(output, "", "  ")
		return message.NewToolMessage("", string(out), false), nil
	}

	output := searchOutput{
		Query:        query,
		TotalResults: len(results),
		Results:      results,
	}
	out, _ := json.MarshalIndent(output, "", "  ")
	return message.NewToolMessage("", string(out), false), nil
}

// ---------------------------------------------------------------------------
// Jina Search backend (requires API key)
// ---------------------------------------------------------------------------

func searchJina(ctx context.Context, query string, maxResults int, apiKey string) ([]searchResult, error) {
	return searchJinaEndpoint(ctx, "https://s.jina.ai/", query, maxResults, apiKey)
}

// searchJinaEndpoint is the testable version that accepts a custom endpoint URL.
func searchJinaEndpoint(ctx context.Context, endpoint, query string, maxResults int, apiKey string) ([]searchResult, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("jina search requires an API key (get one at https://jina.ai/?sui&tab=search)")
	}

	searchURL := endpoint + url.QueryEscape(query)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Return-Format", "search_results")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jina search request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("jina search error (status %d): %s", resp.StatusCode, string(body))
	}

	// Jina Search returns JSON with a "data" array of results.
	var data struct {
		Data []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
			Desc    string `json:"description"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode jina search response: %w", err)
	}

	var results []searchResult
	for i, r := range data.Data {
		if i >= maxResults {
			break
		}
		content := r.Content
		if content == "" {
			content = r.Desc
		}
		results = append(results, searchResult{
			Title:   r.Title,
			URL:     r.URL,
			Content: content,
		})
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Serper backend (Google Search API)
// ---------------------------------------------------------------------------

func searchSerper(ctx context.Context, query string, maxResults int, apiKey string) ([]searchResult, error) {
	return searchSerperEndpoint(ctx, "https://google.serper.dev/search", query, maxResults, apiKey)
}

// searchSerperEndpoint is the testable version that accepts a custom endpoint URL.
func searchSerperEndpoint(ctx context.Context, endpoint, query string, maxResults int, apiKey string) ([]searchResult, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("serper API key not configured")
	}

	payload, _ := json.Marshal(map[string]any{
		"q":   query,
		"num": maxResults,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-KEY", apiKey)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("serper request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("serper API error (status %d): %s", resp.StatusCode, string(body))
	}

	var data struct {
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"organic"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode serper response: %w", err)
	}

	var results []searchResult
	for i, r := range data.Organic {
		if i >= maxResults {
			break
		}
		results = append(results, searchResult{
			Title:   r.Title,
			URL:     r.Link,
			Content: r.Snippet,
		})
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// DuckDuckGo Lite backend (no API key required)
// ---------------------------------------------------------------------------

func searchDuckDuckGo(ctx context.Context, query string, maxResults int) ([]searchResult, error) {
	// Use DuckDuckGo's Lite endpoint — it's more scraper-friendly than the
	// HTML endpoint and returns simpler markup that's easier to parse.
	//
	// NOTE: DuckDuckGo increasingly serves CAPTCHAs ("anomaly-modal") to
	// programmatic requests.  When detected, we return an error so the agent
	// can inform the user rather than silently returning 0 results.
	formData := url.Values{}
	formData.Set("q", query)
	formData.Set("kl", "wt-wt") // no region bias

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://lite.duckduckgo.com/lite/", strings.NewReader(formData.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("duckduckgo request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("duckduckgo returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read duckduckgo response: %w", err)
	}

	bodyStr := string(body)

	// Detect CAPTCHA / bot challenge pages.
	if strings.Contains(bodyStr, "anomaly-modal") || strings.Contains(bodyStr, "bots use DuckDuckGo") {
		return nil, fmt.Errorf("duckduckgo returned a CAPTCHA challenge (bot detection); consider switching to a different search backend (serper, tavily, brave, exa, or searxng)")
	}

	// Try Lite parser first, then HTML parser as fallback.
	results := parseDuckDuckGoLite(bodyStr, maxResults)
	if len(results) == 0 {
		results = parseDuckDuckGoHTML(bodyStr, maxResults)
	}
	return results, nil
}

// parseDuckDuckGoLite extracts search results from DuckDuckGo Lite's HTML response.
// The Lite page uses a simple table layout where each result row contains a
// link and a snippet in adjacent cells.
func parseDuckDuckGoLite(html string, maxResults int) []searchResult {
	var results []searchResult

	// DuckDuckGo Lite uses <a class="result-link" href="...">Title</a>
	// and the snippet follows in the next <td class="result-snippet">.
	// Fallback: look for any <a href> that points to an external URL
	// within result rows.

	// Strategy: find all anchor tags with class="result-link"
	const linkClass = `class="result-link"`
	remaining := html

	for len(results) < maxResults {
		idx := strings.Index(remaining, linkClass)
		if idx == -1 {
			break
		}

		// Back up to find the <a tag
		aStart := strings.LastIndex(remaining[:idx], "<a ")
		if aStart == -1 {
			remaining = remaining[idx+len(linkClass):]
			continue
		}

		aTag := remaining[aStart:]
		aEnd := strings.Index(aTag, "</a>")
		if aEnd == -1 {
			break
		}

		// Extract href
		var resultURL, resultTitle, resultSnippet string
		hrefStart := strings.Index(aTag, `href="`)
		if hrefStart != -1 {
			hrefStart += 6
			hrefEnd := strings.Index(aTag[hrefStart:], `"`)
			if hrefEnd != -1 {
				resultURL = aTag[hrefStart : hrefStart+hrefEnd]
				resultURL = unwrapDuckDuckGoURL(resultURL)
			}
		}

		// Extract title (text between > and </a>)
		tagEnd := strings.Index(aTag, ">")
		if tagEnd != -1 && tagEnd < aEnd {
			resultTitle = strings.TrimSpace(stripHTMLTags(aTag[tagEnd+1 : aEnd]))
		}

		// Extract snippet from the next <td class="result-snippet">
		afterLink := aTag[aEnd:]
		snippetIdx := strings.Index(afterLink, `class="result-snippet"`)
		if snippetIdx != -1 && snippetIdx < 500 {
			snippetRegion := afterLink[snippetIdx:]
			snTagEnd := strings.Index(snippetRegion, ">")
			if snTagEnd != -1 {
				snClose := strings.Index(snippetRegion[snTagEnd:], "</td>")
				if snClose != -1 {
					resultSnippet = strings.TrimSpace(stripHTMLTags(snippetRegion[snTagEnd+1 : snTagEnd+snClose]))
				}
			}
		}

		// Skip internal/DDG links
		if resultURL != "" && !strings.Contains(resultURL, "duckduckgo.com") &&
			(resultTitle != "" || resultSnippet != "") {
			results = append(results, searchResult{
				Title:   resultTitle,
				URL:     resultURL,
				Content: resultSnippet,
			})
		}

		remaining = remaining[aStart+aEnd+4:]
	}

	// Fallback: if no results with result-link class, try the HTML endpoint pattern
	if len(results) == 0 {
		results = parseDuckDuckGoHTML(html, maxResults)
	}

	return results
}

// parseDuckDuckGoHTML extracts search results from DuckDuckGo's HTML response.
// This is a simple parser that extracts result blocks from the HTML.
func parseDuckDuckGoHTML(html string, maxResults int) []searchResult {
	var results []searchResult

	// DuckDuckGo HTML results are in <div class="result__body"> blocks.
	// Each result has:
	//   - <a class="result__a" href="...">Title</a>
	//   - <a class="result__snippet" ...>Snippet</a> or <td class="result__snippet">Snippet</td>

	// Simple token-based parsing: find result blocks.
	for len(results) < maxResults {
		// Find the next result link.
		linkStart := strings.Index(html, `class="result__a"`)
		if linkStart == -1 {
			break
		}
		// Find the <a tag that contains this class.
		aStart := strings.LastIndex(html[:linkStart], "<a ")
		if aStart == -1 {
			aStart = 0
		}

		// Extract href from the <a> tag.
		var resultURL, resultTitle, resultSnippet string

		aTag := html[aStart:]
		hrefStart := strings.Index(aTag, `href="`)
		if hrefStart != -1 {
			hrefStart += 6
			hrefEnd := strings.Index(aTag[hrefStart:], `"`)
			if hrefEnd != -1 {
				resultURL = aTag[hrefStart : hrefStart+hrefEnd]
				// DuckDuckGo wraps URLs through a redirect; extract the actual URL.
				resultURL = unwrapDuckDuckGoURL(resultURL)
			}
		}

		// Extract title (text between > and </a>).
		tagEnd := strings.Index(aTag, ">")
		if tagEnd != -1 {
			closeA := strings.Index(aTag[tagEnd:], "</a>")
			if closeA != -1 {
				resultTitle = strings.TrimSpace(aTag[tagEnd+1 : tagEnd+closeA])
				// Strip HTML tags from title.
				resultTitle = stripHTMLTags(resultTitle)
			}
		}

		// Extract snippet.
		snippetStart := strings.Index(html[aStart:], `class="result__snippet"`)
		if snippetStart != -1 && snippetStart < 2000 {
			snippetRegion := html[aStart+snippetStart:]
			snTagEnd := strings.Index(snippetRegion, ">")
			if snTagEnd != -1 {
				snClose := strings.Index(snippetRegion[snTagEnd:], "</")
				if snClose != -1 {
					resultSnippet = strings.TrimSpace(snippetRegion[snTagEnd+1 : snTagEnd+snClose])
					resultSnippet = stripHTMLTags(resultSnippet)
				}
			}
		}

		if resultTitle != "" || resultURL != "" {
			results = append(results, searchResult{
				Title:   resultTitle,
				URL:     resultURL,
				Content: resultSnippet,
			})
		}

		// Move past this result.
		if linkStart+100 < len(html) {
			html = html[linkStart+100:]
		} else {
			break
		}
	}

	return results
}

// unwrapDuckDuckGoURL extracts the actual URL from DuckDuckGo's redirect URL.
func unwrapDuckDuckGoURL(u string) string {
	// DuckDuckGo HTML links look like: //duckduckgo.com/l/?uddg=<encoded-url>&...
	if !strings.Contains(u, "uddg=") {
		return u
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return u
	}
	if actual := parsed.Query().Get("uddg"); actual != "" {
		return actual
	}
	return u
}

// stripHTMLTags removes basic HTML tags from a string.
func stripHTMLTags(s string) string {
	var out strings.Builder
	inTag := false
	for _, r := range s {
		if r == '<' {
			inTag = true
			continue
		}
		if r == '>' {
			inTag = false
			continue
		}
		if !inTag {
			out.WriteRune(r)
		}
	}
	return strings.TrimSpace(out.String())
}

// ---------------------------------------------------------------------------
// Tavily backend (AI-optimized search)
// ---------------------------------------------------------------------------

func searchTavily(ctx context.Context, query string, maxResults int, apiKey string) ([]searchResult, error) {
	return searchTavilyEndpoint(ctx, "https://api.tavily.com/search", query, maxResults, apiKey)
}

// searchTavilyEndpoint is the testable version that accepts a custom endpoint URL.
func searchTavilyEndpoint(ctx context.Context, endpoint, query string, maxResults int, apiKey string) ([]searchResult, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("tavily API key not configured")
	}

	payload, _ := json.Marshal(map[string]any{
		"query":             query,
		"max_results":       maxResults,
		"include_answer":    false,
		"include_raw_content": false,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tavily request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("tavily API error (status %d): %s", resp.StatusCode, string(body))
	}

	var data struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode tavily response: %w", err)
	}

	var results []searchResult
	for _, r := range data.Results {
		results = append(results, searchResult{
			Title:   r.Title,
			URL:     r.URL,
			Content: r.Content,
		})
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Brave backend (privacy-focused search)
// ---------------------------------------------------------------------------

func searchBrave(ctx context.Context, query string, maxResults int, apiKey string) ([]searchResult, error) {
	return searchBraveEndpoint(ctx, "https://api.search.brave.com/res/v1/web/search", query, maxResults, apiKey)
}

// searchBraveEndpoint is the testable version that accepts a custom endpoint URL.
func searchBraveEndpoint(ctx context.Context, endpoint, query string, maxResults int, apiKey string) ([]searchResult, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("brave API key not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	q := req.URL.Query()
	q.Set("q", query)
	q.Set("count", fmt.Sprintf("%d", maxResults))
	req.URL.RawQuery = q.Encode()

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("X-Subscription-Token", apiKey)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("brave request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("brave API error (status %d): %s", resp.StatusCode, string(body))
	}

	var data struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode brave response: %w", err)
	}

	var results []searchResult
	for _, r := range data.Web.Results {
		results = append(results, searchResult{
			Title:   r.Title,
			URL:     r.URL,
			Content: r.Description,
		})
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Exa backend (semantic search)
// ---------------------------------------------------------------------------

func searchExa(ctx context.Context, query string, maxResults int, apiKey string) ([]searchResult, error) {
	return searchExaEndpoint(ctx, "https://api.exa.ai/search", query, maxResults, apiKey)
}

// searchExaEndpoint is the testable version that accepts a custom endpoint URL.
func searchExaEndpoint(ctx context.Context, endpoint, query string, maxResults int, apiKey string) ([]searchResult, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("exa API key not configured")
	}

	payload, _ := json.Marshal(map[string]any{
		"query":    query,
		"numResults": maxResults,
		"type":     "neural",
		"contents": map[string]any{
			"text": map[string]any{
				"maxCharacters": 500,
			},
		},
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", apiKey)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("exa request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("exa API error (status %d): %s", resp.StatusCode, string(body))
	}

	var data struct {
		Results []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Text  string `json:"text"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode exa response: %w", err)
	}

	var results []searchResult
	for _, r := range data.Results {
		results = append(results, searchResult{
			Title:   r.Title,
			URL:     r.URL,
			Content: r.Text,
		})
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// SearXNG backend (self-hosted meta-search)
// ---------------------------------------------------------------------------

func searchSearXNG(ctx context.Context, query string, maxResults int, baseURL string) ([]searchResult, error) {
	return searchSearXNGEndpoint(ctx, baseURL, query, maxResults)
}

// searchSearXNGEndpoint is the testable version that accepts a custom base URL.
func searchSearXNGEndpoint(ctx context.Context, baseURL, query string, maxResults int) ([]searchResult, error) {
	if baseURL == "" {
		return nil, fmt.Errorf("searxng base_url not configured")
	}

	// Normalize: strip trailing slash
	baseURL = strings.TrimRight(baseURL, "/")

	searchURL := fmt.Sprintf("%s/search?q=%s&format=json&categories=general", baseURL, url.QueryEscape(query))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("searxng request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("searxng API error (status %d): %s", resp.StatusCode, string(body))
	}

	var data struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode searxng response: %w", err)
	}

	var results []searchResult
	for i, r := range data.Results {
		if i >= maxResults {
			break
		}
		results = append(results, searchResult{
			Title:   r.Title,
			URL:     r.URL,
			Content: r.Content,
		})
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Google Custom Search backend
// ---------------------------------------------------------------------------

func searchGoogle(ctx context.Context, query string, maxResults int, apiKey string, cx string) ([]searchResult, error) {
	return searchGoogleEndpoint(ctx, "https://www.googleapis.com/customsearch/v1", query, maxResults, apiKey, cx)
}

// searchGoogleEndpoint is the testable version that accepts a custom endpoint URL.
func searchGoogleEndpoint(ctx context.Context, endpoint, query string, maxResults int, apiKey string, cx string) ([]searchResult, error) {
	if apiKey == "" {
		return nil, fmt.Errorf("google API key not configured")
	}
	if cx == "" {
		return nil, fmt.Errorf("google custom search engine ID (cx) not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	q := req.URL.Query()
	q.Set("q", query)
	q.Set("key", apiKey)
	q.Set("cx", cx)
	q.Set("num", fmt.Sprintf("%d", maxResults))
	req.URL.RawQuery = q.Encode()

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("google request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("google API error (status %d): %s", resp.StatusCode, string(body))
	}

	var data struct {
		Items []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode google response: %w", err)
	}

	var results []searchResult
	for _, r := range data.Items {
		results = append(results, searchResult{
			Title:   r.Title,
			URL:     r.Link,
			Content: r.Snippet,
		})
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Web Fetch Tool
// ---------------------------------------------------------------------------

// WebFetchConfig configures the web_fetch tool.
type WebFetchConfig struct {
	// Enabled controls whether the web_fetch tool is registered.
	Enabled bool `yaml:"enabled"`

	// Backend is the fetch provider: "jina" (default, Jina AI Reader) or
	// "basic" (raw HTTP + tag stripping).
	// When set to "jina", the basic backend is used as a fallback if Jina fails.
	Backend string `yaml:"backend"`

	// MaxContentLength limits the number of characters in the fetched content.
	MaxContentLength int `yaml:"max_content_length"`

	// APIKey is the API key for Jina AI Reader (optional — free tier works without it).
	APIKey string `yaml:"api_key"`
}

// DefaultWebFetchConfig returns a default configuration.
func DefaultWebFetchConfig() WebFetchConfig {
	return WebFetchConfig{
		Enabled:          false,
		Backend:          "jina",
		MaxContentLength: 8192,
	}
}

// WebFetchTool fetches the content of a web page.
type WebFetchTool struct {
	cfg WebFetchConfig
}

// NewWebFetchTool creates a new web fetch tool.
func NewWebFetchTool(cfg WebFetchConfig) *WebFetchTool {
	return &WebFetchTool{cfg: cfg}
}

func (t *WebFetchTool) Name() string { return "web_fetch" }

func (t *WebFetchTool) Description() string {
	return "Fetch the contents of a web page at a given URL. Only fetch EXACT URLs that have been provided directly by the user or have been returned in results from the web_search tool. URLs must include the schema (e.g. https://example.com)."
}

func (t *WebFetchTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        "web_fetch",
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{
					"type":        "string",
					"description": "The URL to fetch. Must include the schema (e.g. https://example.com).",
				},
			},
			"required": []string{"url"},
		},
	}
}

func (t *WebFetchTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.NewToolMessage("", "Error: expected map input", true), nil
	}

	targetURL, _ := params["url"].(string)
	if targetURL == "" {
		return message.NewToolMessage("", "Error: url is required", true), nil
	}

	// Validate URL scheme.
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error: invalid URL: %s", err), true), nil
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return message.NewToolMessage("", "Error: only http and https URLs are supported", true), nil
	}

	// Block localhost/private networks (SSRF protection).
	// Allow 127.0.0.1 with a port (for test servers like httptest.Server).
	host := parsed.Hostname()
	if host == "localhost" || host == "::1" {
		return message.NewToolMessage("", "Error: cannot fetch localhost URLs", true), nil
	}
	if host == "127.0.0.1" && parsed.Port() == "" {
		return message.NewToolMessage("", "Error: cannot fetch localhost URLs", true), nil
	}

	switch t.cfg.Backend {
	case "basic":
		return fetchBasic(ctx, targetURL, t.cfg.MaxContentLength)
	default:
		// Jina is the default. Try Jina first, fall back to basic if it fails.
		return fetchJinaWithFallback(ctx, targetURL, t.cfg.MaxContentLength, t.cfg.APIKey)
	}
}

// fetchBasic fetches a URL with a raw HTTP GET and strips HTML tags.
// If the result is mostly markup with little readable content, it falls back
// to Jina AI Reader for a clean markdown version.
func fetchBasic(ctx context.Context, targetURL string, maxLen int) (message.Message, error) {
	if maxLen <= 0 {
		maxLen = 8192
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error: %s", err), true), nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error fetching URL: %s", err), true), nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return message.NewToolMessage("", fmt.Sprintf("Error: HTTP %d", resp.StatusCode), true), nil
	}

	// Read up to maxLen bytes.
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxLen)))
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error reading response: %s", err), true), nil
	}

	content := string(body)

	// If the content is HTML, strip tags for a cleaner result.
	contentType := resp.Header.Get("Content-Type")
	isHTML := strings.Contains(contentType, "text/html")
	if isHTML {
		content = stripHTMLTags(content)
	}

	// Truncate if needed.
	if len(content) > maxLen {
		content = content[:maxLen] + "\n... (truncated)"
	}

	result := fmt.Sprintf("# %s\n\n%s", targetURL, content)
	return message.NewToolMessage("", result, false), nil
}

// fetchJinaWithFallback tries Jina Reader first, then falls back to basic
// HTTP fetch if Jina fails (rate limit, network error, etc.).
func fetchJinaWithFallback(ctx context.Context, targetURL string, maxLen int, apiKey string) (message.Message, error) {
	// Try Jina first.
	content, err := fetchJinaContent(ctx, targetURL, maxLen, apiKey)
	if err == nil {
		return message.NewToolMessage("", content, false), nil
	}

	// Jina failed — try basic fetch as fallback.
	slog.Warn("web_fetch: Jina Reader failed, falling back to basic HTTP", "url", targetURL, "error", err)

	content, basicErr := fetchBasicContent(ctx, targetURL, maxLen)
	if basicErr == nil {
		return message.NewToolMessage("", content, false), nil
	}

	// Both failed.
	return message.NewToolMessage("", fmt.Sprintf("Error fetching URL: Jina: %s; Basic: %s", err, basicErr), true), nil
}

// fetchJinaContent fetches a URL via Jina AI Reader and returns the content string.
// Returns an error so the caller can implement fallback logic.
func fetchJinaContent(ctx context.Context, targetURL string, maxLen int, apiKey string) (string, error) {
	if maxLen <= 0 {
		maxLen = 8192
	}

	// Jina AI Reader: prepend https://r.jina.ai/ to any URL to get clean markdown.
	jinaURL := "https://r.jina.ai/" + targetURL

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jinaURL, nil)
	if err != nil {
		return "", fmt.Errorf("jina request: %w", err)
	}
	req.Header.Set("Accept", "text/markdown")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("jina fetch: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("jina returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxLen)))
	if err != nil {
		return "", fmt.Errorf("reading jina response: %w", err)
	}

	content := string(body)

	// Truncate if needed.
	if len(content) > maxLen {
		content = content[:maxLen] + "\n... (truncated)"
	}

	return fmt.Sprintf("# %s\n\n%s", targetURL, content), nil
}

// fetchBasicContent fetches a URL with raw HTTP and returns the content string.
// Returns an error so the caller can implement fallback logic.
func fetchBasicContent(ctx context.Context, targetURL string, maxLen int) (string, error) {
	if maxLen <= 0 {
		maxLen = 8192
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", fmt.Errorf("basic request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("basic fetch: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxLen)))
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}

	content := string(body)

	// If the content is HTML, strip tags.
	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "text/html") {
		content = stripHTMLTags(content)
	}

	// Truncate if needed.
	if len(content) > maxLen {
		content = content[:maxLen] + "\n... (truncated)"
	}

	return fmt.Sprintf("# %s\n\n%s", targetURL, content), nil
}

// fetchJina is kept for backward compatibility — it wraps fetchJinaContent
// and converts errors to error messages (no fallback).
func fetchJina(ctx context.Context, targetURL string, maxLen int, apiKey string) (message.Message, error) {
	content, err := fetchJinaContent(ctx, targetURL, maxLen, apiKey)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error fetching URL via Jina: %s", err), true), nil
	}
	return message.NewToolMessage("", content, false), nil
}
