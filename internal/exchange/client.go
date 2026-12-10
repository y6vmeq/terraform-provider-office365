// Package exchange is a client for the Exchange Online admin API that the
// ExchangeOnlineManagement PowerShell module uses (InvokeCommand).
package exchange

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-azure-sdk/sdk/auth"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const (
	maxAttempts = 7
	concurrency = 4
)

// Params are the parameters of a cmdlet.
type Params map[string]any

// Options configure a Client.
type Options struct {
	Endpoint   string // for example https://outlook.office365.com
	TenantID   string
	Authorizer auth.Authorizer
	UserAgent  string
}

// Client runs cmdlets in one tenant. It is safe for concurrent use.
type Client struct {
	opts     Options
	base     *url.URL
	endpoint string
	http     *http.Client
	slots    chan struct{}

	createMu sync.Mutex
	locks    sync.Map // object id -> *sync.Mutex
	warnings sync.Map // object id -> last warning

	softMu   sync.Mutex
	soft     []Mailbox
	softTime time.Time

	// PollInterval is the first pause between two reads that wait for replication.
	PollInterval time.Duration
}

// NewClient returns a client for one tenant.
func NewClient(o Options) (*Client, error) {
	base, err := url.Parse(o.Endpoint)
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("invalid Exchange Online endpoint %q", o.Endpoint)
	}
	if o.TenantID == "" {
		return nil, errors.New("the tenant ID is empty")
	}
	return &Client{
		opts:         o,
		base:         base,
		endpoint:     base.JoinPath("adminapi/beta", o.TenantID, "InvokeCommand").String(),
		slots:        make(chan struct{}, concurrency),
		PollInterval: time.Second,
		http: &http.Client{
			Timeout: 2 * time.Minute,
			// The token must never follow a redirect to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Lock serialises writes to one object. Exchange answers 200 to parallel permission
// changes of one mailbox but keeps only one of them.
func (c *Client) Lock(id string) (unlock func()) {
	m, _ := c.locks.LoadOrStore(strings.ToLower(id), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// LockCreate serialises "check that the address is free, then create".
func (c *Client) LockCreate() (unlock func()) {
	c.createMu.Lock()
	return c.createMu.Unlock
}

// Warning returns the last warning Exchange gave for a write to the object. Exchange
// answers 200 to some changes it refuses and explains the refusal only in a warning.
func (c *Client) Warning(id string) string {
	w, _ := c.warnings.Load(strings.ToLower(id))
	s, _ := w.(string)
	return s
}

type call struct {
	cmdlet string
	params Params
	// anchor is the ExchangeGuid of the mailbox whose server must run the cmdlet.
	anchor string
	// once: do not repeat after an unknown outcome, the cmdlet is not idempotent.
	once bool
}

// invoke runs one cmdlet and returns all pages of the result.
func invoke[T any](ctx context.Context, c *Client, in call) ([]T, error) {
	body, err := json.Marshal(map[string]any{"CmdletInput": map[string]any{"CmdletName": in.cmdlet, "Parameters": in.params}})
	if err != nil {
		return nil, err
	}
	write := !strings.HasPrefix(in.cmdlet, "Get-")
	if write {
		defer c.forgetSoftDeleted()
	}
	out := []T{}
	for next := c.endpoint; next != ""; {
		raw, err := c.post(ctx, next, in, body)
		if err != nil {
			return nil, err
		}
		var page struct {
			Value    []T      `json:"value"`
			Next     string   `json:"@odata.nextLink"`
			Warnings []string `json:"@adminapi.warnings"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("%s: decoding the response: %w", in.cmdlet, err)
		}
		if id, ok := in.params["Identity"].(string); ok && write {
			c.warnings.Delete(strings.ToLower(id))
			if len(page.Warnings) > 0 {
				c.warnings.Store(strings.ToLower(id), in.cmdlet+": "+strings.Join(page.Warnings, " "))
			}
		}
		for _, w := range page.Warnings {
			tflog.Warn(ctx, "Exchange Online warning", map[string]any{"cmdlet": in.cmdlet, "warning": w})
		}
		out = append(out, page.Value...)
		if next = page.Next; next != "" {
			u, err := url.Parse(next)
			if err != nil || u.Scheme != c.base.Scheme || u.Host != c.base.Host {
				return nil, fmt.Errorf("%s: the next page is on another host, the token was not sent", in.cmdlet)
			}
		}
	}
	return out, nil
}

// post sends one request. 429 is always repeated: the cmdlet was not executed.
func (c *Client) post(ctx context.Context, target string, in call, body []byte) ([]byte, error) {
	refreshed := false
	for attempt := 1; ; attempt++ {
		raw, retryAfter, err := c.send(ctx, target, in, body)
		if err == nil {
			return raw, nil
		}
		if err.Status == http.StatusUnauthorized && !refreshed {
			refreshed = true
			if a, ok := c.opts.Authorizer.(auth.CachingAuthorizer); ok && a.InvalidateCachedTokens() == nil {
				continue
			}
		}
		retry := err.Status == http.StatusTooManyRequests || (!in.once && IsOutcomeUnknown(err))
		if !retry || attempt >= maxAttempts || ctx.Err() != nil {
			return nil, err
		}
		delay := min(c.PollInterval<<(attempt-1), 30*time.Second)
		delay = max(delay+rand.N(delay/4+1), retryAfter)
		tflog.Info(ctx, "retrying an Exchange Online request", map[string]any{"cmdlet": in.cmdlet, "status": err.Status, "attempt": attempt, "delay": delay.String()})
		if sleep(ctx, delay) != nil {
			return nil, err
		}
	}
}

func (c *Client) send(ctx context.Context, target string, in call, body []byte) ([]byte, time.Duration, *Error) {
	fail := func(err error) ([]byte, time.Duration, *Error) {
		return nil, 0, &Error{Cmdlet: in.cmdlet, Message: err.Error()}
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return fail(ctx.Err())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return fail(err)
	}
	token, err := c.opts.Authorizer.Token(ctx, req)
	if err != nil {
		// Status 401 keeps an authentication failure from being repeated as a network error.
		return nil, 0, &Error{Cmdlet: in.cmdlet, Status: http.StatusUnauthorized, Message: "obtaining an access token: " + err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Prefer", "odata.maxpagesize=1000")
	if c.opts.UserAgent != "" {
		req.Header.Set("User-Agent", c.opts.UserAgent)
	}
	if in.anchor != "" {
		req.Header.Set("X-AnchorMailbox", "MBX:"+in.anchor+"@"+c.opts.TenantID)
	}

	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	tflog.Debug(ctx, "Exchange Online request", map[string]any{"cmdlet": in.cmdlet, "status": resp.StatusCode, "ms": time.Since(start).Milliseconds()})
	// 403 comes with a broken gzip body. The status alone already says that nothing was executed.
	if refused := resp.StatusCode >= 400 && resp.StatusCode < 500; err != nil && !refused {
		return fail(err)
	}
	if resp.StatusCode == http.StatusOK {
		return raw, 0, nil
	}
	e := parseError(in.cmdlet, resp.StatusCode, raw)
	if resp.StatusCode == http.StatusForbidden {
		e.Message += ". The authenticated principal has no Exchange Online role that allows this cmdlet"
	}
	secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return nil, min(time.Duration(secs)*time.Second, 2*time.Minute), e
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Pause waits for n poll intervals.
func (c *Client) Pause(ctx context.Context, n int) error {
	return sleep(ctx, time.Duration(n)*c.PollInterval)
}

// WaitFor polls until check reports nothing missing inRow times in a row, or until the
// context ends. Directory servers disagree for a while after a write, so one good answer
// proves little.
func (c *Client) WaitFor(ctx context.Context, inRow int, check func() (missing string, err error)) error {
	delay, good, last := c.PollInterval, 0, ""
	for {
		missing, err := check()
		switch {
		case err != nil && ctx.Err() != nil && last != "":
			return fmt.Errorf("timed out waiting for Exchange Online: %s", last)
		case err != nil:
			return err
		case missing == "":
			if good++; good >= inRow {
				return nil
			}
		default:
			good, last = 0, missing
			delay = min(delay*3/2, 10*c.PollInterval)
		}
		if err := sleep(ctx, delay); err != nil {
			if last == "" {
				last = "the change is not confirmed by repeated reads"
			}
			return fmt.Errorf("timed out waiting for Exchange Online: %s", last)
		}
	}
}
