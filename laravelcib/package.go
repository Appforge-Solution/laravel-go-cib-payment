// Package laravelcib registers an immutable CIB client in Laravel Go.
package laravelcib

import (
	"context"
	"errors"
	"regexp"
	"strings"

	cib "github.com/Appforge-Solution/laravel-go-cib-payment"
	laravel "go.laravel.com"
)

type provider struct{}

// New returns a provider for laravel.Options.Packages.
func New() laravel.Package { return provider{} }

// From resolves the singleton from the Laravel application context.
func From(ctx context.Context) *cib.Client { return laravel.ServicesOf[*cib.Client](ctx) }

// Register loads merchant settings and binds the shared CIB client to Laravel.
func (provider) Register(app *laravel.Registrar) error {
	env := app.Env()
	load := func(p string) cib.Account {
		a := cib.NewAccount(env.String(p+"MERCHANT_ID", ""), env.String(p+"API_PASSWORD", ""), env.String(p+"WEBHOOK_SECRET", ""))
		a.Sandbox = env.Bool(p+"SANDBOX", false)
		return a
	}
	cfg := cib.Config{
		Default:          load("CIB_"),
		Accounts:         map[string]cib.Account{},
		CurrencyAccounts: map[string]string{},
		BaseURL:          env.String("CIB_BASE_URL", cib.DefaultBaseURL),
		Version:          env.Int("CIB_VERSION", cib.DefaultVersion),
	}
	valid := regexp.MustCompile("^[a-z][a-z0-9_]*$")
	for _, name := range env.List("CIB_ACCOUNTS") {
		if _, ok := cfg.Accounts[name]; ok || !valid.MatchString(name) {
			return errors.New("invalid or duplicate CIB_ACCOUNTS entry")
		}
		cfg.Accounts[name] = load("CIB_" + strings.ToUpper(name) + "_")
	}
	for _, code := range []string{"HUF", "EUR", "USD"} {
		if name := env.String("CIB_"+code+"_ACCOUNT", ""); name != "" {
			cfg.CurrencyAccounts[code] = name
		}
	}
	if e := env.Err(); e != nil {
		return e
	}
	client, e := cib.New(cfg)
	if e != nil {
		return e
	}
	app.Services(client)
	return nil
}
