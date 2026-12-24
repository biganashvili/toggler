# Docs site

The source of https://biganashvili.github.io/toggler/, built with VitePress.

```sh
npm ci
npm run dev      # preview while editing
npm run build    # fails on dead links
./test/run.sh    # runs the documented commands; needs Docker and port 8080
```

- The API reference is generated from `api/openapi.yaml`. A new tag needs an entry in `.vitepress/tags.mjs`.
- CI runs the `sh` code blocks in `quickstart.md` and `operate/upgrade-backup.md`. Mark examples that shouldn't run as `shell`.
- `public/docker-compose.yml` names the released version. Update it, and the versions in `operate/install.md` and `test/proxies.yml`, after each release.

`.github/workflows/docs.yml` publishes the site from main.
