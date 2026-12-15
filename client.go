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
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the CIB PayNow gateway origin used when Config.BaseURL is empty.
const DefaultBaseURL = "https://cibpaynow.gateway.mastercard.com"

// DefaultVersion is the REST API version used when Config.Version is zero.
const DefaultVersion = 100

// Account holds server-only credentials. NewAccount keeps them out of formatted and JSON output.
type Account struct {
	MerchantID  string
	Sandbox     bool
	credentials func() (string, string)
}

// NewAccount pairs a merchant ID and API password with an optional webhook secret.
func NewAccount(id, password, webhookSecret string) Account {
	return Account{MerchantID: id, credentials: func() (string, string) { return password, webhookSecret }}
}

// Config selects merchant accounts, currency routing and the gateway endpoint.
type Config struct {
	Default  Account
	Accounts map[string]Account
	// CurrencyAccounts maps ISO codes to account names. By default EUR selects "eur", etc.
	CurrencyAccounts map[string]string
	BaseURL          string
	Version          int
}

// Client performs PayNow operations for a selected merchant account.
type Client struct {
	accounts   map[string]Account
	currencies map[string]string
	current    Account
	base       string
	version    int
	http       *http.Client
}

// ErrInvalid indicates invalid merchant configuration or payment parameters.
var ErrInvalid = errors.New("cib: invalid payment parameters")

// ErrResponse indicates a malformed or inconsistent gateway response.
var ErrResponse = errors.New("cib: invalid gateway response")

// ErrTransport indicates an HTTP transport failure. Reconcile writes before retrying.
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

// CheckoutScriptURL returns the Hosted Checkout script URL on the configured gateway.
func (c *Client) CheckoutScriptURL() string { return c.base + "/static/checkout/checkout.min.js" }

// GatewayError describes an HTTP or API rejection and any field validation details.
type GatewayError struct {
	Status                                    int
	Cause, Explanation, Field, ValidationType string
}

// Error formats the HTTP status, cause and explanation reported by the gateway.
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

func supported(code string) bool { return code == "HUF" || code == "EUR" || code == "USD" }

// maxExactFloat is 2^53, the largest magnitude at which float64 holds every integer exactly.
const maxExactFloat = 1 << 53

// minorUnits converts a finite, non-negative major-unit value to exact minor units.
// The value must be a whole number of minor units: either the nearest float64 to
// that decimal (e.g. 19.95) or within 1e-6 of it after scaling (e.g. 0.1+0.2).
func minorUnits(value, scale float64) (int64, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false
	}
	scaled := value * scale
	rounded := math.Round(scaled)
	if math.Abs(scaled-rounded) > 1e-6 && rounded/scale != value {
		return 0, false
	}
	if rounded > maxExactFloat {
		return 0, false
	}
	return int64(rounded), true
}

// FormatAmount converts a positive major-unit amount to the canonical MPGS decimal string.
// HUF accepts whole forints up to 1e12 ("14900"). EUR and USD accept at most two
// decimals below 1e11 ("12.30"). NaN, infinities, zero, negative values and excess
// precision such as 1.001 are rejected, so floating-point noise never reaches the gateway.
func FormatAmount(amount float64, currency string) (string, error) {
	if !supported(currency) {
		return "", ErrInvalid
	}
	if currency == "HUF" {
		units, ok := minorUnits(amount, 1)
		if !ok || units < 1 || units > 1_000_000_000_000 {
			return "", ErrInvalid
		}
		return strconv.FormatInt(units, 10), nil
	}
	units, ok := minorUnits(amount, 100)
	if !ok || units < 1 || units >= 10_000_000_000_000 {
		return "", ErrInvalid
	}
	return fmt.Sprintf("%d.%02d", units/100, units%100), nil
}
