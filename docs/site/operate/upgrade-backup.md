# Upgrade and back up

<!-- CI runs every ```sh block on this page, in order, after the
quickstart's (test/run.sh). Use ```shell for examples that shouldn't run. -->

Everything Toggler stores is in Postgres, so backing up Toggler means backing up that database. Keep your environment variables somewhere safe too, especially `EMERGENCY_WEBHOOK_SECRET`.

## Back up

If your Postgres provider makes automatic backups, use those. Otherwise use `pg_dump`:

```shell
pg_dump --format=custom --file=toggler.dump "$DATABASE_URL"
```

With the [quickstart's](/quickstart) Docker Compose setup:

```sh
docker compose exec -T postgres pg_dump -U toggler --format=custom toggler > toggler.dump
```

Toggler can keep running during a backup. The dump holds password hashes, your flag values and the single sign-on client secret, so store it securely.

## Restore

Stop **every** copy of Toggler first. A running copy could write to the database during the restore, and would keep serving flags from memory. Your apps keep their last values in the meantime.

```shell
pg_restore --clean --if-exists --no-owner --dbname="$DATABASE_URL" toggler.dump
```

With Docker Compose:

```sh
docker compose stop toggler
docker compose exec -T postgres pg_restore -U toggler --clean --if-exists --dbname=toggler < toggler.dump
docker compose start toggler
until curl -fs localhost:8080/readyz; do sleep 1; done
```

SDK keys, API tokens and passwords from the time of the backup work again, including any that you revoked since. Revoke those again.

## Upgrade

1. Read the [release notes](https://github.com/biganashvili/toggler/releases). A new major version can contain breaking changes.
2. Back up the database. **You can't downgrade without a backup**, because schema changes are never undone.
3. Start the new version.

With Helm, use the chart version that matches the release:

```shell
helm upgrade toggler oci://ghcr.io/biganashvili/charts/toggler --version <new version> --reset-then-reuse-values
```

With the quickstart's Docker Compose setup:

```shell
TOGGLER_VERSION=<new version> docker compose up -d
```

The first new copy to start updates the schema while the others wait, and each copy reports ready on `/readyz` when it's done. With several copies, replace them one at a time so there's always one serving. Avoid changing flags until all of them are replaced.

### Running migrations yourself

With `AUTO_MIGRATE=false`, Toggler doesn't touch the schema. To upgrade, start one copy with `AUTO_MIGRATE=true`, wait until it's ready, and then start the rest.

## Go back to an earlier version

1. Stop every copy.
2. Restore the backup you made before upgrading.
3. Start the earlier version.

Changes made after that backup are lost.
