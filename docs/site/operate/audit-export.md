# Audit export and retention

Send audit events to your monitoring and security tools, download them as files, and delete old ones. This is a paid feature: without a [license](/api/license) that covers `audit_export`, its endpoints answer `402`, and the audit log is kept with no time limit.

An admin sets it up under **Audit log**, then **Export and retention**. The [API](/api/audit-export) does the same.

## Stream events

Enter a destination, and Toggler sends it every audit event from then on. The first is the change you just made, so you can see at once that it works. The page shows how many events are waiting and why the last delivery failed, if it did.

| Destination | What it gets |
|---|---|
| `https://…` or `http://…` | A `POST` with up to 100 events as JSON: `{"events": [ … ]}` |
| `tls://host:port` or `tcp://host:port` | Syslog: one RFC 5424 message per event, with the event as JSON |

Events arrive in order. If the destination fails, Toggler tries again, after 2 seconds at first and up to every 5 minutes, and later events wait. A retry can deliver an event twice, so ignore an `id` you have already seen.

### Webhooks

The receiver must answer with a `2xx` status within 10 seconds. Redirects count as failures. Check that a request is from Toggler with the signing secret: the `X-Signature` header is `sha256=` followed by the hex HMAC-SHA256 of the raw body.

```js
const expected = "sha256=" + crypto.createHmac("sha256", secret).update(rawBody).digest("hex");
const ok = header.length === expected.length && crypto.timingSafeEqual(Buffer.from(header), Buffer.from(expected));
```

### Syslog

Messages use octet-counting framing (RFC 6587), facility 13 (log audit), and severity 5 (notice), or 4 (warning) for an emergency override. The message ID is the action, such as `flag.value.updated`.

Prefer `tls://`: `tcp://` is not encrypted. The server's certificate must be trusted by the machine or container that runs Toggler. Syslog doesn't confirm messages, so some can be lost if the server crashes while receiving. Use a webhook if that matters.

## Download events

On the **Audit log** page, set filters and choose **Download CSV** or **Download JSON**. From a script, use an admin's API token:

```sh
curl -fsS -H "Authorization: Bearer $TOGGLER_TOKEN" -o audit.csv \
  "https://toggler.example.com/api/v1/audit/export?format=csv&from=2026-12-01T00:00:00Z"
```

In CSV files, `before` and `after` are JSON. An actor or reason that a spreadsheet would run as a formula starts with `'`.

## Delete old events

Set how many days to keep events, from 30 to 3650. Older events are deleted at once, and then every hour. **Deleted events can't be recovered**, except from a backup. This includes events still waiting to be streamed.

## When the license expires

For 30 days nothing changes. After that, streaming pauses and old events are no longer deleted. New events wait, and are sent when you install a new license, unless they are by then older than your retention. Downloads keep working.
