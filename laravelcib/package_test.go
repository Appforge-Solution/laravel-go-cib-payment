package laravelcib_test

import (
	"github.com/Appforge-Solution/laravel-go-cib-payment/laravelcib"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"testing"
)

func TestProvider(t *testing.T) {
	env := config.NewEnv(map[string]string{"APP_ENV": "testing", "CACHE_STORE": "memory", "SESSION_DRIVER": "memory", "LOG_CHANNEL": "stderr", "CIB_MERCHANT_ID": "main", "CIB_API_PASSWORD": "fixture", "CIB_ACCOUNTS": "eur", "CIB_EUR_MERCHANT_ID": "TESTe", "CIB_EUR_API_PASSWORD": "fixture"})
	app, e := laravel.New(laravel.Options{Env: env, Packages: []laravel.Package{laravelcib.New()}})
	if e != nil {
		t.Fatal(e)
	}
	defer app.Close()
	ctx := app.Context(t.Context())
	c := laravelcib.From(ctx)
	eur, e := c.ForCurrency("EUR")
	if e != nil || !eur.IsSandbox() || c.IsSandbox() || laravelcib.From(ctx) != c {
		t.Fatal("provider")
	}
}
