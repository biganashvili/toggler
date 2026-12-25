# Capacity

One copy of Toggler with 2 CPUs and the Helm chart's default 512 MiB memory limit held **10,000 streaming connections**, delivered every flag change to all of them within 0.2 seconds, and answered **over 130,000 flag fetches a second** at the same time.

These are results from one machine, not a guarantee: see [how it was measured](#how-it-was-measured).

## Streaming connections

Each app instance that uses [streaming](/concepts#how-changes-reach-your-app) keeps one connection open. Memory is what limits them.

| Streams | Memory limit | Peak memory | CPU while idle | A change reached 99% of streams in | The last one in |
|---|---|---|---|---|---|
| 10,000 | 512 MiB | 451 MiB | 0.02 cores | 145 ms | 151 ms |
| 20,000 | 1 GiB | 904 MiB | 0.03 cores | 262 ms | 272 ms |
| 50,000 | 2 GiB | 1,849 MiB | 0.11 cores | 729 ms | 760 ms |

No stream missed a change or was dropped. The streams were opened all at once, as after a restart: 10,000 took 0.3 seconds and 50,000 took 5. With 20,000 streams, 512 MiB was not enough: the server ran out of memory while they connected.

## Flag fetches

`GET /sdk/v1/flags`, with the streams above open and the server's 2 CPUs fully used:

| Streams open | Fetches per second | When nothing changed (`304`) | 99% answered in |
|---|---|---|---|
| 10,000 | 138,000 | 177,000 | 2.5 ms |
| 20,000 | 138,000 | 172,000 | 2.3 ms |
| 50,000 | 93,000 | 115,000 | 4.8 ms |

An app that polls every 30 seconds makes one fetch in that time, so for polling apps CPU is rarely the limit.

Sending a change to every stream briefly keeps the server busy, and fetches wait meanwhile. At 1,000 fetches a second with a change about every 2 seconds, 99% were answered within 55 ms with 10,000 streams, and within 690 ms with 50,000. Providers fetch in the background, so evaluating a flag never waits for this.

## More flags

The tables are for an environment with 100 flags, a 5 KB response. With 500 flags (27 KB) and 10,000 streams, a copy still stayed within 512 MiB, peaking at 472 MiB. A change reached every stream within 189 ms, and it answered 104,000 fetches a second.

## Choosing a size

- **Give each copy room for every stream.** When a copy stops, its streams reconnect to the others. With the chart's default of two copies, one must be able to hold them all.
- **Up to 10,000 streams:** the chart's default of 512 MiB.
- **More:** about 512 MiB for every 10,000 streams, set with the chart's `resources.limits.memory`. Leave more room if you have many flags or apps on slow networks, as unsent data waits in the server's memory.
- **Watch** `ff_sse_connections` and the container's memory.

Toggler reads its container's memory limit at startup and keeps within it as far as it can. Version 0.1.1 and earlier don't, and can be killed under heavy load: there, set `GOMEMLIMIT` to about 80% of the limit, such as `400MiB` for 512 MiB.

## How it was measured

Measured in December 2026 on an Apple M4 with 10 cores, in Docker Desktop. The server was limited to 2 CPUs. Postgres and the program making the load ran beside it on the same machine, so there was no real network, TLS or load balancer in between. Expect longer delays in production, and check the limits of your [load balancer](/operate/load-balancers) too. Each size was measured once, with five changes timed on every stream.

To repeat it on your own hardware, with Docker and `jq` installed:

```shell
git clone https://github.com/biganashvili/toggler && cd toggler
loadtest/run.sh 10000
SERVER_MEMORY=1g loadtest/run.sh 20000
LOADTEST_ARGS='-flags 500' loadtest/run.sh 10000
```

Each run takes about a minute once the images are built, and prints its results as JSON.
