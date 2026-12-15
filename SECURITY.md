# Security policy

Report vulnerabilities privately through [GitHub Security Advisories](https://github.com/Appforge-Solution/laravel-go-cib-payment/security/advisories/new) or the [maintainer's contact form](https://appforge.hu/). Include the package version, runtime, impact and a minimal reproduction with synthetic data. Omit merchant credentials, authentication headers, session IDs, payment data and customer records.

## Operating the integration

- Keep credentials in server-side secret storage. Protect cached framework configuration. Rotate exposed credentials in Merchant Administration and reload application workers.
- Restrict outbound requests to the intended gateway. Leave TLS verification enabled. Redact Authorization, X-Notification-Secret and indicators in HTTP tracing and access logs. Avoid recording entire requests, configuration or responses.
- Limit webhook body sizes and verify using the secret for the original merchant. Enforce uniqueness for notification and transaction IDs within the account and order. The shared secret does not provide replay protection.
- Reconcile against the local attempt and retrieved order before fulfilling it. Hold uncertain writes for reconciliation. Never automatically repeat a payment after a transport failure.
- Keep the runtime and dependencies patched. Use test merchants and synthetic orders during development.
