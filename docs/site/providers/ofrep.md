# Other languages (OFREP)

Toggler implements the [OpenFeature Remote Evaluation Protocol](https://openfeature.dev/specification/appendix-c), so you can use a generic OFREP provider in any language that has one. You can also call it over plain HTTP.

::: warning Prefer Toggler's own provider if there is one
The [Go](/providers/go), [Node.js](/providers/node) and [Java](/providers/java) providers keep flags in memory. The generic server-side OFREP providers below ask Toggler for every evaluation instead, so each one waits on the network, and you get your defaults while Toggler is unreachable. They don't report usage either, so flags can be shown as stale.
:::

Use your server's address as the base URL, and an environment's SDK key.

## Node.js

```shell
npm install @openfeature/server-sdk @openfeature/ofrep-provider
```

```js
import { OpenFeature } from "@openfeature/server-sdk";
import { OFREPProvider } from "@openfeature/ofrep-provider";

await OpenFeature.setProviderAndWait(
  new OFREPProvider({
    baseUrl: "http://localhost:8080",
    headers: [["Authorization", `Bearer ${process.env.TOGGLER_SDK_KEY}`]],
  }),
);
const enabled = await OpenFeature.getClient().getBooleanValue("new-checkout", false);
```

## Go

```shell
go get github.com/open-feature/go-sdk github.com/open-feature/go-sdk-contrib/providers/ofrep
```

```go
provider := ofrep.NewProvider("http://localhost:8080",
	ofrep.WithBearerToken(os.Getenv("TOGGLER_SDK_KEY")))
if err := openfeature.SetProviderAndWait(provider); err != nil {
	log.Print(err)
}
enabled := openfeature.NewDefaultClient().Boolean(ctx, "new-checkout", false, openfeature.EvaluationContext{})
```

For other languages, look for an OFREP provider in the [OpenFeature ecosystem](https://openfeature.dev/ecosystem).

## Plain HTTP

```shell
curl -X POST localhost:8080/ofrep/v1/evaluate/flags/new-checkout \
  -H "Authorization: Bearer $TOGGLER_SDK_KEY"
```

```json
{"key":"new-checkout","value":true,"reason":"STATIC","variant":"dev","metadata":{}}
```

- `variant` is the environment's key.
- An unknown or archived flag returns `404` with `"errorCode":"FLAG_NOT_FOUND"`.
- `POST /ofrep/v1/evaluate/flags` returns every flag. Send its `ETag` back as `If-None-Match` to get a `304` when nothing changed.
- You can send the key as `X-API-Key` instead.
- The evaluation context is accepted but ignored, because Toggler has no targeting yet.

::: danger Keep SDK keys on the server
An SDK key can read every flag in its environment. Don't ship one in a browser or mobile app.
:::
