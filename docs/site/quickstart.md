# Quickstart

<!-- CI runs every ```sh block on this page, in order (test/run.sh). Use
```shell for examples that shouldn't run. -->

Start Toggler, create a flag, and read it. This takes about 5 minutes. You need Docker with Compose, and `curl`.

## 1. Start the server

```sh
mkdir -p toggler && cd toggler
curl -fsSLO https://biganashvili.github.io/toggler/docker-compose.yml
docker compose up -d
until curl -fs localhost:8080/readyz; do sleep 1; done
```

It prints `ready` once Toggler has set up its database.

## 2. Create a flag

You can do this in the browser or in the terminal. Pick one.

### In the browser

1. Open [localhost:8080](http://localhost:8080) and create the first admin.
2. Create a project with the key `shop`, and open it.
3. On the **Environments** tab, create an environment with the key `dev`.
4. On the **Flags** tab, create a flag with the key `new-checkout`. Leave the type as **Boolean** and the initial value off.
5. On the **SDK keys** tab, choose **Create key**, then **Copy as export line**. The key is shown only once.
6. Paste the line into your terminal and run it.

### In the terminal

Create the first admin and log in:

```sh
curl -fsS localhost:8080/api/v1/setup -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"change-me-please"}'
curl -fsS -c cookies.txt localhost:8080/api/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"change-me-please"}'
```

Then create a project, an environment, a flag and an SDK key:

```sh
api() { curl -fsS -b cookies.txt -H 'Content-Type: application/json' "$@"; }
api localhost:8080/api/v1/projects -d '{"key":"shop"}'
api localhost:8080/api/v1/projects/shop/environments -d '{"key":"dev"}'
api localhost:8080/api/v1/projects/shop/flags -d '{"key":"new-checkout","type":"boolean","value":false}'
export TOGGLER_SDK_KEY=$(api -X POST localhost:8080/api/v1/projects/shop/environments/dev/sdk-keys | sed -E 's/.*"key":"([^"]+)".*/\1/')
echo "$TOGGLER_SDK_KEY"
```

The SDK key starts with `ffs_` and is shown only once.

## 3. Read the flag

```sh
curl -fsS localhost:8080/sdk/v1/flags -H "Authorization: Bearer $TOGGLER_SDK_KEY"
```

```json
{"environment":"dev","version":2,"flags":{"new-checkout":{"type":"boolean","value":false}}}
```

That's your first flag.

## 4. Watch it change

Open a stream in the terminal. It prints the flags now, and again after every change:

```shell
curl -N localhost:8080/sdk/v1/stream -H "Authorization: Bearer $TOGGLER_SDK_KEY"
```

Leave it running. Turn the flag on in the browser: open `new-checkout`, switch the `dev` value, and choose **Save**. Or, if you used the terminal, run this in the same shell after stopping the stream with Ctrl-C:

```sh
api -X PUT localhost:8080/api/v1/projects/shop/flags/new-checkout/values/dev \
  -d '{"value":true,"expected_revision":1}'
```

The new value is served within about a second.

## Next steps

- Use the flag in your app: [Go](/providers/go), [Node.js](/providers/node), [Java](/providers/java), or [any language through OFREP](/providers/ofrep).
- Learn how projects, environments and approvals fit together in [Concepts](/concepts).
- [Install Toggler](/operate/install) for your team.

To remove everything you created here, including the database, run `docker compose down -v` in the `toggler` directory.
