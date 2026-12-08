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
	body, err := graphQLBody(query, vars)
	if err != nil {
		return nil, err
	}
	h := header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	var data json.RawMessage
	resp, err := c.Do(ctx, Request{
		Method: http.MethodPost, URL: endpoint, Header: h, Body: body,
		CacheKey: BodyKey(endpoint, body), TTL: ttl,
		Check: func(b []byte) error {
			var err error
			data, err = graphQLData(c.Name, b)
			return err
		},
	})
	if err != nil {
		return nil, err
	}
	if data == nil {
		if data, err = graphQLData(c.Name, resp); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	return data, nil
}

// graphQLData returns a response's data, or its errors as one error.
func graphQLData(name string, resp []byte) (json.RawMessage, error) {
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(resp, &env); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(env.Errors) > 0 {
		var msgs []string
		for _, e := range env.Errors {
			msgs = append(msgs, e.Message)
		}
		return nil, fmt.Errorf("%s: %s", name, strings.Join(msgs, "; "))
	}
	return env.Data, nil
}

func graphQLBody(query string, vars map[string]any) ([]byte, error) {
	return json.Marshal(map[string]any{"query": query, "variables": vars})
}

// CachedGraphQL decodes the live cached answer to a query, as GraphQL
// would return it, into out; ok is false when there is none (or ctx asks
// for fresh data).
func CachedGraphQL(ctx context.Context, c *Client, endpoint, query string, vars map[string]any, out any) (ok bool, err error) {
	if c.Cache == nil || IsFresh(ctx) {
		return false, nil
	}
	body, err := graphQLBody(query, vars)
	if err != nil {
		return false, err
	}
	resp, ok, err := c.Cache.Get(ctx, c.Name, BodyKey(endpoint, body), c.Now())
	if err != nil || !ok {
		return false, err
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(resp, &env) != nil || json.Unmarshal(env.Data, out) != nil {
		return false, nil
	}
	return true, nil
}

// CacheGraphQL stores data as the answer to a query, so that a later
// GraphQL call with the same query and variables is served from the
// cache: how a batched request (several aliased queries in one) caches
// each of its parts.
func CacheGraphQL(ctx context.Context, c *Client, endpoint, query string, vars map[string]any, data json.RawMessage, ttl time.Duration) error {
	if c.Cache == nil || ttl <= 0 {
		return nil
	}
	body, err := graphQLBody(query, vars)
	if err != nil {
		return err
	}
	resp, err := json.Marshal(map[string]json.RawMessage{"data": data})
	if err != nil {
		return err
	}
	return c.Cache.Put(ctx, c.Name, BodyKey(endpoint, body), resp, c.Now(), ttl)
}
