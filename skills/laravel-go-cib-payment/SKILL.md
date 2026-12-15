---
name: laravel-go-cib-payment
description: Integrate or troubleshoot CIB Bank PayNow Hosted Checkout, MPGS REST transactions, browser returns and webhooks in Go and Laravel Go using github.com/Appforge-Solution/laravel-go-cib-payment.
---

# CIB PayNow integration

Read the [SDK examples](https://github.com/Appforge-Solution/laravel-go-cib-payment#quickstart) and [request fixtures](https://github.com/Appforge-Solution/laravel-go-cib-payment/blob/main/testdata/gateway.json) for the installed version.

- Start with `github.com/Appforge-Solution/laravel-go-cib-payment`. Go 1.27+. The core uses only the standard library. The optional `laravelcib` package imports `go.laravel.com v0.3.0`. Resolve the existing client through the framework when available.
- Select `ForAccount()` or `ForCurrency()` from trusted local configuration. Use the same scoped merchant on return, webhook and transaction routes. Sandbox testing requires CIB-issued TEST credentials.
- Use `InitiateCheckout`, `cib.VerifyReturn`, `VerifyWebhook`, `RetrieveOrder`, `RetrieveTransaction`, `Capture`, `Refund`, `Void`. Pass `Operation: cib.Authorize` to authorize first. Pass an empty refund target for gateway selection. Use `errors.As` with `*cib.GatewayError` for `Status`, `Cause`, `Explanation`, `Field` and `ValidationType`. Order status is a string-backed `cib.Status`. Read `json.Number` values with `.String()`.
- Calculate the amount server-side in whole HUF or exact EUR/USD decimals. Save a unique payment attempt and its success indicator before returning the session ID. Load the SDK script and call `Checkout.configure({ session: { id } })`.
- Treat resultIndicator as browser feedback. Verify X-Notification-Secret before handling webhook data. Deduplicate notifications and reconcile order ID, currency, captured amount and refunds against the local attempt. Fulfill once inside a database transaction.
- Persist a fresh transaction ID for each financial operation. A refund or void target identifies the earlier transaction. Resolve ambiguous outcomes by retrieving it and the order before any retry.
- Exercise invalid secrets, duplicate deliveries, mismatched totals and partial captures with local fixtures. Run `go test -race ./... && go vet ./...` in the SDK checkout. Avoid live financial operations during verification.
