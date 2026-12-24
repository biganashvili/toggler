# Outages and events

This applies to Toggler's [Go](/providers/go), [Node.js](/providers/node) and [Java](/providers/java) providers. They all pass the same [conformance suite](https://github.com/biganashvili/toggler/tree/main/conformance).

Evaluation reads from memory. It never waits on the network, and it never throws or panics.

## What an evaluation returns

| Situation | Value | Reason or error code |
|---|---|---|
| The flag exists | Its value | `STATIC` |
| The flag doesn't exist or is archived | Your default | `FLAG_NOT_FOUND` |
| You asked for the wrong type | Your default | `TYPE_MISMATCH` |
| No flags have arrived yet | Your default | `PROVIDER_NOT_READY` |

## When Toggler can't be reached

- **Your app is running:** it keeps the last values it received, however long the outage lasts. The provider retries in the background.
- **Your app is starting:** the first attempt fails after at most 10 seconds, and evaluations return your defaults until Toggler answers. Waiting for the provider reports an error; treat it as non-fatal.

To start with known values even during an outage, give the provider a **bootstrap**: a saved copy of the environment's flags. For example, save one while building your app:

```shell
curl -fsS https://toggler.example.com/sdk/v1/flags \
  -H "Authorization: Bearer $TOGGLER_SDK_KEY" -o flags.json
```

## Streaming

The provider reconnects by itself when a stream drops. After three failed reconnects in a row it falls back to polling, and tries to stream again every 5 minutes.

## Events

Subscribe to these through the OpenFeature SDK:

| Event | When |
|---|---|
| `PROVIDER_READY` | The first flags arrived, or contact resumed after going stale |
| `PROVIDER_CONFIGURATION_CHANGED` | Flags changed; the event lists their keys |
| `PROVIDER_STALE` | Nothing heard from Toggler for 5 minutes; the last values are still used |
| `PROVIDER_ERROR` | The first attempt failed, or Toggler rejected the SDK key |

When a key is rejected, the provider keeps the last values and tries again every 5 minutes. To switch keys without that gap, [rotate them](/concepts#sdk-keys-and-api-tokens).
