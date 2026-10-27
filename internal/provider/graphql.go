package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// GraphQL posts a query to endpoint through c and decodes data into out.
// A response with errors fails, even with HTTP 200. The cache key covers
// the query and variables, never the headers (which hold credentials).
func GraphQL(ctx context.Context, c *Client, endpoint string, header http.Header, query string, vars map[string]any, ttl time.Duration, out any) (json.RawMessage, error) {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return nil, err
	}
	h := header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	resp, err := c.Do(ctx, Request{
		Method: http.MethodPost, URL: endpoint, Header: h, Body: body,
		CacheKey: BodyKey(endpoint, body), TTL: ttl,
	})
	if err != nil {
		return nil, err
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(resp, &env); err != nil {
		return nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	if len(env.Errors) > 0 {
		var msgs []string
		for _, e := range env.Errors {
			msgs = append(msgs, e.Message)
		}
		if c.Cache != nil {
			// Don't keep serving a cached error.
			c.Cache.DB.ExecContext(ctx, `DELETE FROM provider_cache WHERE provider = ? AND key = ?`, c.Name, BodyKey(endpoint, body))
		}
		return nil, fmt.Errorf("%s: %s", c.Name, strings.Join(msgs, "; "))
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	return env.Data, nil
}
