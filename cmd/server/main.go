// Command server runs the feature flag service.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/biganashvili/toggler/ee/auditexport"
	"github.com/biganashvili/toggler/ee/scim"
	"github.com/biganashvili/toggler/ee/sso"
	"github.com/biganashvili/toggler/internal/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := app.Run(ctx, os.Getenv, os.Stdout, sso.Extension, scim.Extension, auditexport.Extension)
	stop()
	os.Exit(code)
}
