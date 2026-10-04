package actionrequest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client interface {
	Create(context.Context, Create) (Request, error)
	Get(context.Context, string) (Request, error)
	Report(context.Context, string, Result) error
}

type HTTPClient struct {
	base *url.URL
	key  string
	http *http.Client
}

func NewHTTPClient(baseURL, apiKey string) (*HTTPClient, error) {
	base, err := url.Parse(baseURL)
	if err != nil || base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("Prelo URL and API key are required")
	}
	return &HTTPClient{base: base, key: apiKey, http: &http.Client{Timeout: 10 * time.Second}}, nil
}

func (c *HTTPClient) call(ctx context.Context, method, path string, body any, out any, allowed ...int) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	u := c.base.JoinPath(path)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	for _, status := range allowed {
		if resp.StatusCode == status {
			if out == nil {
				return nil
			}
			return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
		}
	}
	return fmt.Errorf("Prelo action request returned HTTP %d", resp.StatusCode)
}

func (c *HTTPClient) Create(ctx context.Context, in Create) (Request, error) {
	var out Request
	err := c.call(ctx, http.MethodPost, "/api/v1/action-requests", in, &out, http.StatusCreated, http.StatusOK)
	return out, err
}
func (c *HTTPClient) Get(ctx context.Context, id string) (Request, error) {
	var out Request
	err := c.call(ctx, http.MethodGet, "/api/v1/action-requests/"+url.PathEscape(id), nil, &out, http.StatusOK)
	return out, err
}
func (c *HTTPClient) Report(ctx context.Context, id string, result Result) error {
	return c.call(ctx, http.MethodPost, "/api/v1/action-requests/"+url.PathEscape(id)+"/result", result, nil, http.StatusOK, http.StatusCreated)
}
