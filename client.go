// Package cib implements CIB PayNow Hosted Checkout and MPGS REST transactions.
package cib

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const DefaultBaseURL = "https://cibpaynow.gateway.mastercard.com"
const DefaultVersion = 100

// Account holds server-only credentials. NewAccount keeps them out of formatted and JSON output.
type Account struct {
	MerchantID  string
	Sandbox     bool
	credentials func() (string, string)
}

func NewAccount(id, password, webhookSecret string) Account {
	return Account{MerchantID: id, credentials: func() (string, string) { return password, webhookSecret }}
}

type Config struct {
	Default  Account
	Accounts map[string]Account
	// CurrencyAccounts maps ISO codes to account names. By default EUR selects "eur", etc.
	CurrencyAccounts map[string]string
	BaseURL          string
	Version          int
}

type Client struct {
	accounts   map[string]Account
	currencies map[string]string
	current    Account
	base       string
	version    int
	http       *http.Client
}

var ErrInvalid = errors.New("cib: invalid payment parameters")
var ErrResponse = errors.New("cib: invalid gateway response")
var ErrTransport = errors.New("cib: transport failure; reconcile before retrying")

func validID(s string) bool { return strings.TrimSpace(s) != "" && s != "." && s != ".." }
func validEndpoint(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(s, "?#") {
		return false
	}
	loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	return u.Scheme == "https" || (u.Scheme == "http" && loopback)
}

// New validates credentials and takes a snapshot of the account maps.
func New(cfg Config) (*Client, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if cfg.Version == 0 {
		cfg.Version = DefaultVersion
	}
	if !validEndpoint(base) || cfg.Version < 1 {
		return nil, ErrInvalid
	}
	c := &Client{
		base: base, version: cfg.Version,
		accounts: map[string]Account{"default": cfg.Default},
		current:  cfg.Default, currencies: map[string]string{},
		http: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	for name, account := range cfg.Accounts {
		if name == "" || name == "default" {
			return nil, ErrInvalid
		}
		c.accounts[name] = account
	}
	for _, a := range c.accounts {
		if !validID(a.MerchantID) || strings.ContainsAny(a.MerchantID, ":\r\n") || a.credentials == nil {
			return nil, ErrInvalid
		}
		pass, secret := a.credentials()
		if strings.TrimSpace(pass) == "" || (secret != "" && !secretPattern.MatchString(secret)) {
			return nil, ErrInvalid
		}
	}
	for code, name := range cfg.CurrencyAccounts {
		if _, ok := c.accounts[name]; !ok || !supported(code) {
			return nil, ErrInvalid
		}
		c.currencies[code] = name
	}
	return c, nil
}

// ForAccount returns a client scoped to the named merchant.
func (c *Client) ForAccount(name string) (*Client, error) {
	a, ok := c.accounts[name]
	if !ok {
		return nil, errors.New("cib: unknown merchant account")
	}
	scoped := *c
	scoped.current = a
	return &scoped, nil
}

// ForCurrency selects a configured mapping or the lowercase ISO account name.
func (c *Client) ForCurrency(code string) (*Client, error) {
	if !supported(code) {
		return nil, ErrInvalid
	}
	name, ok := c.currencies[code]
	if !ok {
		name = strings.ToLower(code)
	}
	return c.ForAccount(name)
}

// IsSandbox reports the TEST prefix or the explicit sandbox flag. It never switches credentials.
func (c *Client) IsSandbox() bool {
	return c.current.Sandbox || strings.HasPrefix(c.current.MerchantID, "TEST")
}

func (c *Client) CheckoutScriptURL() string { return c.base + "/static/checkout/checkout.min.js" }

type GatewayError struct {
	Status                                    int
	Cause, Explanation, Field, ValidationType string
}

func (e *GatewayError) Error() string {
	return fmt.Sprintf("cib: HTTP %d %s %s", e.Status, e.Cause, e.Explanation)
}

func (c *Client) request(ctx context.Context, method string, path []string, payload, out any) error {
	uri := fmt.Sprintf("%s/api/rest/version/%d/merchant/%s", c.base, c.version, url.PathEscape(c.current.MerchantID))
	for _, part := range path {
		if !validID(part) {
			return ErrInvalid
		}
		uri += "/" + url.PathEscape(part)
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return ErrInvalid
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, uri, body)
	if err != nil {
		return ErrInvalid
	}
	password, secret := c.current.credentials()
	user := "merchant." + c.current.MerchantID
	req.SetBasicAuth(user, password)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrTransport
	}
	defer res.Body.Close()
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit {
		return ErrTransport
	}
	var envelope struct {
		Error  *GatewayError
		Result string
	}
	decodeErr := json.Unmarshal(data, &envelope)
	if res.StatusCode < 200 || res.StatusCode >= 300 || envelope.Error != nil || envelope.Result == "ERROR" {
		problem := envelope.Error
		if problem == nil || decodeErr != nil {
			problem = &GatewayError{}
		}
		problem.Status = res.StatusCode
		for _, value := range []*string{&problem.Cause, &problem.Explanation, &problem.Field, &problem.ValidationType} {
			for _, token := range []string{base64.StdEncoding.EncodeToString([]byte(user + ":" + password)), password, secret} {
				if token != "" {
					*value = strings.ReplaceAll(*value, token, "[redacted]")
				}
			}
		}
		return problem
	}
	if decodeErr != nil || json.Unmarshal(data, out) != nil {
		return ErrResponse
	}
	return nil
}

var decimalPattern = regexp.MustCompile("^[0-9]+([.][0-9]{1,2})?$")

func supported(code string) bool { return code == "HUF" || code == "EUR" || code == "USD" }

// FormatAmount accepts positive major-unit decimal strings, never floating point.
func FormatAmount(value, code string) (string, error) {
	if !supported(code) || !decimalPattern.MatchString(value) {
		return "", ErrInvalid
	}
	whole, frac, _ := strings.Cut(value, ".")
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	frac = (frac + "00")[:2]
	if (whole == "0" && frac == "00") || (code != "HUF" && len(whole) > 11) {
		return "", ErrInvalid
	}
	if code == "HUF" {
		if frac != "00" || len(whole) > 13 || (len(whole) == 13 && whole != "1000000000000") {
			return "", ErrInvalid
		}
		return whole, nil
	}
	return whole + "." + frac, nil
}
