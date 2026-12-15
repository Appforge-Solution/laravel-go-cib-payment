package cib_test

import (
	"encoding/json"
	"errors"
	"fmt"
	cib "github.com/Appforge-Solution/laravel-go-cib-payment"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const secret = "0123456789abcdef0123456789abcdef"

func TestGateway(t *testing.T) {
	data, err := os.ReadFile("testdata/gateway.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Method, Path   string
		Body, Response any
		Status         int
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(count.Add(1)) - 1
		if i >= len(cases) {
			t.Error("unexpected retry")
			w.WriteHeader(500)
			return
		}
		fixture := cases[i]
		user, pass, ok := r.BasicAuth()
		if !ok || user != "merchant.TEST/eu" || pass != "fixture-password" {
			t.Error("bad authentication")
		}
		if r.Method != fixture.Method || r.RequestURI != "/proxy/api/rest/version/99/merchant/TEST%2Feu/"+fixture.Path {
			t.Errorf("request %d: %s %s", i, r.Method, r.RequestURI)
		}
		var body any
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 && json.Unmarshal(raw, &body) != nil {
			t.Error("bad JSON")
		}
		if !reflect.DeepEqual(body, fixture.Body) {
			t.Errorf("wrong body %v", body)
		}
		if fixture.Status == 307 {
			w.Header().Set("Location", "/unexpected")
		}
		w.WriteHeader(fixture.Status)
		json.NewEncoder(w).Encode(fixture.Response)
	}))
	defer server.Close()
	cfg := cib.Config{Default: cib.NewAccount("primary", "fixture-password", secret), Accounts: map[string]cib.Account{"eu": cib.NewAccount("TEST/eu", "fixture-password", secret)}, CurrencyAccounts: map[string]string{"EUR": "eu"}, BaseURL: server.URL + "/proxy/", Version: 99}
	original, err := cib.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	delete(cfg.Accounts, "eu")
	c, err := original.ForCurrency("EUR")
	if err != nil || !c.IsSandbox() || original.IsSandbox() {
		t.Fatal("scope")
	}
	for _, format := range []string{"%+v", "%#v"} {
		if s := fmt.Sprintf(format, []any{cfg, c}); strings.Contains(s, secret) || strings.Contains(s, "fixture-password") {
			t.Fatal("leak")
		}
	}
	ctx := t.Context()
	session, e := c.InitiateCheckout(ctx, cib.Checkout{OrderID: "A/B", Amount: "12.3", Currency: "EUR", Operation: cib.Authorize, MerchantName: "Example", MerchantURL: "https://example.org", ReturnURL: "https://example.org/return", CancelURL: "https://example.org/cancel", TimeoutURL: "https://example.org/timeout", Locale: "hu_HU", Description: "Order", Reference: "r"})
	if e != nil || session.SessionID != "S" || session.SessionVersion != "v" || session.CheckoutMode != "WEBSITE" || session.CheckoutScriptURL != server.URL+"/proxy/static/checkout/checkout.min.js" || !cib.VerifyReturn(session.SuccessIndicator, "expected") {
		t.Fatal(e)
	}
	order, e := c.RetrieveOrder(ctx, "A/B")
	if e != nil || order.Status != cib.PartiallyCaptured || order.TotalAuthorizedAmount != "12.30" || order.TotalCapturedAmount != "10" || order.Transactions[0].Transaction.ID != "t/1" {
		t.Fatal(e)
	}
	tr, e := c.RetrieveTransaction(ctx, "A/B", "t/1")
	if e != nil || tr.Response.GatewayCode != "APPROVED" {
		t.Fatal(e)
	}
	p := cib.Payment{Amount: "10", Currency: "EUR", Reference: "r"}
	if _, e = c.Capture(ctx, "A/B", "t/2", p); e != nil {
		t.Fatal(e)
	}
	if _, e = c.Refund(ctx, "A/B", "t/3", p, "t/2"); e != nil {
		t.Fatal(e)
	}
	if _, e = c.Void(ctx, "A/B", "t/4", "t/2"); e != nil {
		t.Fatal(e)
	}
	_, e = c.RetrieveOrder(ctx, "error")
	var problem *cib.GatewayError
	if !errors.As(e, &problem) || problem.Status != 400 || problem.Cause != "INVALID_REQUEST" || problem.Field != "order.amount" || problem.ValidationType != "INVALID" || problem.Explanation != "[redacted] [redacted]" {
		t.Fatal("error mapping")
	}
	if _, e = c.RetrieveOrder(ctx, "redirect"); !errors.As(e, &problem) || problem.Status != 307 {
		t.Fatal("redirect followed")
	}
	if _, e = c.RetrieveOrder(ctx, "bad"); !errors.Is(e, cib.ErrResponse) {
		t.Fatal(e)
	}
	if _, e = c.RetrieveOrder(ctx, ".."); !errors.Is(e, cib.ErrInvalid) {
		t.Fatal(e)
	}
	purchase, e := c.InitiateCheckout(ctx, cib.Checkout{
		OrderID: "B", Amount: "14900.00", Currency: "HUF",
		MerchantName: "Example", ReturnURL: "https://example.org/return",
	})
	if e != nil || purchase.SessionID != "HUF-SESSION" || purchase.SessionVersion != "" {
		t.Fatal("default purchase", e)
	}
	if _, e = c.RetrieveOrder(ctx, "envelope"); !errors.As(e, &problem) || problem.Status != 200 || problem.Cause != "SERVER_FAILED" {
		t.Fatal("gateway error on HTTP 200")
	}
	if int(count.Load()) != len(cases) {
		t.Fatal("unexpected request count")
	}
}

func TestVerification(t *testing.T) {
	if cib.VerifyReturn("", "") || cib.VerifyReturn("ok", "no") {
		t.Fatal("invalid return")
	}
	a := cib.NewAccount("merchant", "p", secret)
	a.Sandbox = true
	c, e := cib.New(cib.Config{Default: a})
	if e != nil || !c.IsSandbox() {
		t.Fatal(e)
	}
	h := http.Header{"x-notification-secret": {secret}, "x-notification-id": {"001"}, "x-notification-attempt": {"2"}}
	body := []byte(`{"order":{"id":"a"},"transaction":{"id":"b"},"result":"SUCCESS"}`)
	n, e := c.VerifyWebhook(h, body)
	if e != nil || n.Attempt != 2 || n.NotificationID != "001" || n.Transaction.ID != "b" {
		t.Fatal(e)
	}
	if _, e = c.VerifyWebhook(h, nil); e == nil {
		t.Fatal("bad JSON")
	}
	h["x-notification-attempt"] = []string{"-1"}
	if _, e = c.VerifyWebhook(h, body); e == nil {
		t.Fatal("negative attempt")
	}
	h["x-notification-attempt"] = []string{"2"}
	h["x-notification-secret"] = []string{strings.Repeat("x", 32)}
	if _, e = c.VerifyWebhook(h, body); e == nil {
		t.Fatal("incorrect secret")
	}
	h["x-notification-secret"] = []string{secret}
	h.Add("X-Notification-Secret", secret)
	if _, e = c.VerifyWebhook(h, body); e == nil {
		t.Fatal("duplicate")
	}
	if _, e = c.VerifyWebhook(nil, body); e == nil {
		t.Fatal("missing secret")
	}
	if _, e = cib.New(cib.Config{Default: cib.NewAccount("m", "p", "short")}); e == nil {
		t.Fatal("short secret")
	}
}

func TestAmounts(t *testing.T) {
	for _, s := range []string{"0", "-1", "1.1", "1e3", "1,5", " 1", "1.", "1.000", "1000000000001"} {
		if _, e := cib.FormatAmount(s, "HUF"); e == nil {
			t.Error(s)
		}
	}
	if s, e := cib.FormatAmount("001.00", "HUF"); e != nil || s != "1" {
		t.Fatal(s, e)
	}
	if s, e := cib.FormatAmount("0.1", "USD"); e != nil || s != "0.10" {
		t.Fatal(s, e)
	}
}
