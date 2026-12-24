# Node.js

The provider plugs into the [OpenFeature server SDK](https://openfeature.dev/docs/reference/sdks/server/javascript/). It needs Node.js 22.12 or later.

```shell
npm install @biganashvili/toggler-node @openfeature/server-sdk
```

## Read a flag

```js
import { OpenFeature } from "@openfeature/server-sdk";
import { TogglerProvider } from "@biganashvili/toggler-node";

const provider = new TogglerProvider({
  baseUrl: "http://localhost:8080",
  sdkKey: process.env.TOGGLER_SDK_KEY,
});

// Wait for the first flags, but start anyway if Toggler is away.
try {
  await OpenFeature.setProviderAndWait(provider);
} catch (err) {
  console.warn("starting with default flag values:", err.message);
}

const client = OpenFeature.getClient();
console.log("new-checkout:", await client.getBooleanValue("new-checkout", false));

// When your app shuts down; sends the last usage counts.
await OpenFeature.close();
```

The `false` is the default: your app gets it when the flag doesn't exist or no flags have arrived yet.

To start without waiting at all, call `OpenFeature.setProvider(provider)`. Evaluations return defaults until the first flags arrive.

## Options

Durations are milliseconds, or strings such as `"30s"` or `"1m30s"`.

| Option | Default | |
|---|---|---|
| `baseUrl`, `sdkKey` | required | The server, and an environment's SDK key |
| `mode` | `"polling"` | `"streaming"` receives changes within about a second |
| `pollInterval` | 30s | At least 5s |
| `bootstrap` | none | Flags to start with, in the [`GET /sdk/v1/flags`](/api/sdk) format, or the path of a JSON file holding them |
| `requestTimeout` | 10s | The limit for one request |
| `staleAfter` | 5m | How long without contact before `PROVIDER_STALE` |
| `usageReporting` | `true` | `false` stops reporting evaluation counts |
| `logger` | stderr | An OpenFeature `Logger` |
| `fetch` | the global `fetch` | For proxies and custom TLS |

See also [Outages and events](/providers/behavior), and the [source and example app](https://github.com/biganashvili/toggler-node).
