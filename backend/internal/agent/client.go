package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/version"
)

// Client talks to the panel.
type Client struct {
	Panel string
	Token string
	http  *http.Client
}

func NewClient(panel, token string) *Client {
	tr := &http.Transport{
		// No proxy from the environment: the agent talks to the panel directly.
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   4,
	}
	return &Client{Panel: panel, Token: token, http: &http.Client{
		Transport: tr, Timeout: 2 * time.Minute,
		// A redirect could take the token and the certificates to another
		// server: the panel's address is the one in the agent's settings.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// StatusError is an answer of the panel other than 2xx.
type StatusError struct {
	Status int
	Msg    string
}

// Refused: the panel does not know the agent's token.
func Refused(err error) bool {
	var e *StatusError
	return errors.As(err, &e) && e.Status == http.StatusUnauthorized
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("панель ответила %d: %s", e.Status, e.Msg)
}

const (
	maxAnswer = 4 << 20
	maxList   = 32 << 20 // a block list of half a million networks
)

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	return c.postUpTo(ctx, path, maxAnswer, in, out)
}

// postUpTo is post for an answer of at most limit bytes.
func (c *Client) postUpTo(ctx context.Context, path string, limit int64, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Panel+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "mrsmith-agent/"+version.Version)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return fmt.Errorf("ответ панели больше %d МБ", limit>>20)
	}
	if res.StatusCode/100 != 2 {
		var e nodeproto.Error
		if json.Unmarshal(raw, &e) != nil || e.Error == "" {
			e.Error = http.StatusText(res.StatusCode)
		}
		return &StatusError{Status: res.StatusCode, Msg: e.Error}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("панель ответила не JSON: проверьте адрес панели (%w)", err)
	}
	return nil
}

// get fetches a file of the panel, at most limit bytes.
func (c *Client) get(ctx context.Context, path string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Panel+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "mrsmith-agent/"+version.Version)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, &StatusError{Status: res.StatusCode, Msg: http.StatusText(res.StatusCode)}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("файл больше %d МБ", limit>>20)
	}
	return raw, nil
}

func (c *Client) Enroll(ctx context.Context, code string, info nodeproto.Info) (*nodeproto.EnrollResponse, error) {
	var out nodeproto.EnrollResponse
	if err := c.post(ctx, nodeproto.PathEnroll, nodeproto.EnrollRequest{Code: code, Info: info}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Cert(ctx context.Context, id string) (*nodeproto.CertBundle, error) {
	var out nodeproto.CertBundle
	if err := c.post(ctx, nodeproto.PathCert, nodeproto.CertRequest{ID: id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// List fetches one block list from the panel.
func (c *Client) List(ctx context.Context, id string) (*nodeproto.ListBody, error) {
	var out nodeproto.ListBody
	if err := c.postUpTo(ctx, nodeproto.PathList, maxList, nodeproto.ListRequest{ID: id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Wait asks the panel what it wants now; the panel holds the answer.
func (c *Client) Wait(ctx context.Context, req nodeproto.WaitRequest) (*nodeproto.WaitResponse, error) {
	var out nodeproto.WaitResponse
	if err := c.post(ctx, nodeproto.PathWait, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Live sends samples of the last seconds; it returns whether to go on.
func (c *Client) Live(ctx context.Context, ms []nodeproto.Metrics) (bool, error) {
	var out nodeproto.LiveResponse
	if err := c.post(ctx, nodeproto.PathLive, nodeproto.LiveReport{Samples: ms}, &out); err != nil {
		return false, err
	}
	return out.More, nil
}

func (c *Client) Answer(ctx context.Context, a nodeproto.Answer) error {
	var out struct{}
	return c.post(ctx, nodeproto.PathAnswer, a, &out)
}

func (c *Client) Sync(ctx context.Context, req nodeproto.SyncRequest) (*nodeproto.SyncResponse, error) {
	var out nodeproto.SyncResponse
	if err := c.post(ctx, nodeproto.PathSync, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
