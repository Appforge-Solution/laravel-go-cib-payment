# CIB Bank PayNow payment gateway for Go and Laravel Go

[![CI](https://github.com/Appforge-Solution/laravel-go-cib-payment/actions/workflows/ci.yml/badge.svg)](https://github.com/Appforge-Solution/laravel-go-cib-payment/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/Appforge-Solution/laravel-go-cib-payment.svg)](https://pkg.go.dev/github.com/Appforge-Solution/laravel-go-cib-payment)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8.svg)](go.mod)
[![MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

Accept Hungarian online payments through CIB PayNow Hosted Checkout. This independent SDK uses Mastercard Payment Gateway Services (MPGS) REST v100 to initiate purchases or authorizations, retrieve orders and transactions, capture funds, refund payments and void eligible transactions. Card details stay on the hosted payment page.

Go 1.27+. The core uses only the standard library. The optional `laravelcib` package imports `go.laravel.com v0.3.0`.

## Quickstart

Install from the package registry once published.

```sh
go get github.com/Appforge-Solution/laravel-go-cib-payment
```

Set `CIB_MERCHANT_ID` and `CIB_API_PASSWORD` in your server environment. For webhook verification set `CIB_WEBHOOK_SECRET` to the 32-character notification secret configured in Merchant Administration. Start with a CIB-issued `TEST` merchant.

### Laravel Go

Register `laravelcib.New()` with your application's other packages. The provider reads the environment above and binds one immutable client. Resolve it from any Laravel request or job context.

```go
import (
    laravel "go.laravel.com"

    cib "github.com/Appforge-Solution/laravel-go-cib-payment"
    "github.com/Appforge-Solution/laravel-go-cib-payment/laravelcib"
)

// During application setup
app, err := laravel.New(laravel.Options{
    Packages: []laravel.Package{laravelcib.New()},
})
if err != nil { return err }

// In a handler or job with a Laravel context
session, err := laravelcib.From(ctx).InitiateCheckout(ctx, cib.Checkout{
    OrderID: "order-42", Amount: 14900, Currency: "HUF",
    MerchantName: "Example", ReturnURL: "https://example.org/payments/return",
})
```

### Standalone Go

Construct the client once and reuse it across requests.

```go
package payments

import (
    "context"
    "os"

    cib "github.com/Appforge-Solution/laravel-go-cib-payment"
)

func Start(ctx context.Context) (cib.Session, error) {
    client, err := cib.New(cib.Config{Default: cib.NewAccount(
        os.Getenv("CIB_MERCHANT_ID"),
        os.Getenv("CIB_API_PASSWORD"),
        os.Getenv("CIB_WEBHOOK_SECRET"),
    )})
    if err != nil {
        return cib.Session{}, err
    }
    return client.InitiateCheckout(ctx, cib.Checkout{
        OrderID: "order-42", Amount: 19.95, Currency: "EUR",
        MerchantName: "Example", ReturnURL: "https://example.org/payments/return",
    })
}
```

### Amounts

Pass amounts as plain numbers in major units: `14900` for HUF, `19.95` for EUR or USD. Both integer and decimal literals work without casts. The SDK converts every amount to an exact decimal string before sending (`"14900"`, `"19.95"`, `"12.30"`) and rejects anything that is not a clean currency value: `NaN`, infinities, zero, negatives, fractional forints such as `14900.5` and excess precision such as `1.001`. Use `cib.FormatAmount(19.95, "EUR")` to preview the wire value.

### Browser checkout

Use a unique order ID for each payment attempt. Store the success indicator, order ID, account, currency and expected amount on the server. Pass the session ID to the browser using your framework's safe JSON encoder. Load the script from the SDK's checkout URL helper.

```html
<script src="https://cibpaynow.gateway.mastercard.com/static/checkout/checkout.min.js"></script>
<script>
  function openCheckout(id) {
    Checkout.configure({ session: { id } })
    Checkout.showPaymentPage()
  }
</script>
```

Call `openCheckout(id)` from your checkout action. Keep the success indicator and credentials out of page source.

### Returns and webhooks

```go
eur, err := client.ForCurrency("EUR")
store, err := client.ForAccount("eu")
matches := cib.VerifyReturn(storedIndicator, r.URL.Query().Get("resultIndicator"))
event, err := client.VerifyWebhook(r.Header, body)
```

Use these calls independently and check each error. Read the bounded request body as bytes on the webhook route. A verified notification exposes `NotificationID`, `Attempt`, `Order`, `Transaction` and `Result`.

## Accounts and gateway settings

The provider reads the default credentials above. To route HUF through the default merchant and EUR through a dedicated account, set the following values and supply `CIB_EU_MERCHANT_ID`, `CIB_EU_API_PASSWORD` and the matching webhook secret separately.

```dotenv
CIB_ACCOUNTS=eu
CIB_HUF_ACCOUNT=default
CIB_EUR_ACCOUNT=eu
CIB_VERSION=100
CIB_BASE_URL=https://cibpaynow.gateway.mastercard.com
```

- List named accounts as comma-separated lowercase names. For each name use `CIB_<NAME>_MERCHANT_ID`, `API_PASSWORD`, `WEBHOOK_SECRET` and optional `SANDBOX` under the same prefix.
- Select a scoped client with `ForAccount()` or `ForCurrency()`. Currency selection looks for the configured mapping or the lowercase code (`huf`, `eur`, `usd`). Missing accounts fail closed. Keep using the selected client for callbacks and reconciliation.
- `IsSandbox()` and `CheckoutScriptURL()` report the current mode and script URL. The `TEST` prefix or `CIB_SANDBOX=true` sets the sandbox indicator. A flag alone cannot turn live credentials into test credentials. Both profiles use the same host.
- The API root is `/api/rest/version/{version}/merchant/{merchantId}`. Only configure a trusted HTTPS proxy. Loopback HTTP is supported for local tests. The SDK supplies Basic authentication as `merchant.{merchantId}` with the API password and rejects redirects.

## Transactions

These are independent calls. Choose the operation for the current payment state. Use fresh transaction IDs for each write and persist them before sending the request.

```go
order, err := client.RetrieveOrder(ctx, "order-42")
tx, err := client.RetrieveTransaction(ctx, "order-42", "auth-1")
capture, err := client.Capture(ctx, "order-42", "cap-1", cib.Payment{
    Amount: 14900, Currency: "HUF", Reference: "invoice-42",
})
refund, err := client.Refund(ctx, "order-42", "ref-1", cib.Payment{
    Amount: 900, Currency: "HUF", Reference: "return-42",
}, "cap-1")
eurRefund, err := eur.Refund(ctx, "order-43", "ref-2", cib.Payment{
    Amount: 9.95, Currency: "EUR",
}, "")
voided, err := client.Void(ctx, "order-42", "void-1", "auth-1")
```

Pass `Operation: cib.Authorize` to authorize first. Pass an empty refund target for gateway selection. Use `errors.As` with `*cib.GatewayError` for `Status`, `Cause`, `Explanation`, `Field` and `ValidationType`. Order status is a string-backed `cib.Status`. Read `json.Number` values with `.String()`.

Request amounts are positive `float64` major units. HUF uses whole forints up to 1,000,000,000,000. EUR and USD allow at most two decimals. Response amounts stay exact `json.Number` strings; compare them with exact decimal arithmetic.

## Reconciliation and webhook delivery

1. Match the return route to the stored attempt and compare `resultIndicator` with the stored `successIndicator` in constant time. Use the result for browser feedback.
2. On the HTTPS notification route, verify `X-Notification-Secret` before using the payload. The verifier rejects missing or duplicate secrets and parses `X-Notification-Id` and `X-Notification-Attempt`. This is a shared header secret. Deduplicate deliveries and handle out-of-order events.
3. Before fulfillment, retrieve the order under the original merchant. Check the ID, currency, captured and refunded totals and status against local records. An authorization alone does not collect funds. Make fulfillment atomic and idempotent across both routes.
4. Check the transaction result even after HTTP success. On timeouts or unknown outcomes, retrieve the original transaction and order before considering another write. The SDK makes no application-level retries.

## Development

The [gateway fixtures](testdata/gateway.json) drive local HTTP tests with synthetic credentials. Run from a source checkout.

```sh
go test -race ./... && go vet ./...
```

See [security guidance](SECURITY.md) and [the integration index](llms.txt). Install the optional coding skill with `npx skills add Appforge-Solution/laravel-go-cib-payment`.

### Official gateway references

[Initiate Checkout](https://cibpaynow.gateway.mastercard.com/api/documentation/apiDocumentation/rest-json/version/100/operation/Hosted%20Checkout%3A%20Initiate%20Checkout.html) · [Retrieve Order](https://cibpaynow.gateway.mastercard.com/api/documentation/apiDocumentation/rest-json/version/100/operation/Transaction%3A%20%20Retrieve%20Order.html) · [CIB gateway authentication](https://cibpaynow.gateway.mastercard.com/api/documentation/integrationGuidelines/directPayment/sendTransactionRequest.html?locale=en_US)

### More AppForge packages

Other CIB SDKs · [PHP and Laravel](https://github.com/Appforge-Solution/laravel-cib-payment) · [Rust and Laravel Rust](https://github.com/Appforge-Solution/laravel-rust-cib-payment)

[OTP SimplePay](https://github.com/Appforge-Solution/laravel-simplepay) · [Hungarian shipping carriers](https://github.com/Appforge-Solution/laravel-go-hu-carriers)

<sub>Maintained by [AppForge Solution Kft.](https://appforge.hu) — custom enterprise ERP, e-commerce, and production AI engineering in Budapest & the EU.</sub>
