# Go

The provider plugs into the [OpenFeature Go SDK](https://openfeature.dev/docs/reference/sdks/server/go/). It needs Go 1.26 or later.

```shell
go get github.com/biganashvili/toggler-go github.com/open-feature/go-sdk
```

## Read a flag

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	toggler "github.com/biganashvili/toggler-go"
	"github.com/open-feature/go-sdk/openfeature"
)

func main() {
	provider, err := toggler.New(toggler.Options{
		BaseURL: "http://localhost:8080",
		SDKKey:  os.Getenv("TOGGLER_SDK_KEY"),
	})
	if err != nil {
		log.Fatal(err) // only for missing or contradictory options
	}
	defer openfeature.Shutdown() // sends the last usage counts

	// Wait for the first flags, but start anyway if Toggler is away.
	if err := openfeature.SetProviderAndWait(provider); err != nil {
		log.Printf("starting with default flag values: %v", err)
	}

	client := openfeature.NewDefaultClient()
	enabled := client.Boolean(context.Background(), "new-checkout", false, openfeature.EvaluationContext{})
	fmt.Println("new-checkout:", enabled)
}
```

The `false` is the default: your app gets it when the flag doesn't exist or no flags have arrived yet.

To start without waiting at all, call `openfeature.SetProvider(provider)`. Evaluations return defaults until the first flags arrive.

## Options

| Option | Default | |
|---|---|---|
| `BaseURL`, `SDKKey` | required | The server, and an environment's SDK key |
| `Mode` | `ModePolling` | `ModeStreaming` receives changes within about a second |
| `PollInterval` | 30s | At least 5s |
| `Bootstrap` | none | Flags to start with, in the [`GET /sdk/v1/flags`](/api/sdk) format |
| `BootstrapFile` | none | The path of a file holding them |
| `RequestTimeout` | 10s | The limit for one request |
| `StaleAfter` | 5m | How long without contact before `PROVIDER_STALE` |
| `DisableUsageReporting` | `false` | Stops reporting evaluation counts |
| `HTTPClient` | a new `http.Client` | For proxies and custom TLS |
| `Logger` | `slog.Default()` | Where the provider logs |

See also [Outages and events](/providers/behavior), and the [source and example app](https://github.com/biganashvili/toggler-go).
