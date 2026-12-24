# Releasing

A release is a `vX.Y.Z` tag on main. Pushing it runs
`.github/workflows/release.yml`, which:

1. checks the tag is `vX.Y.Z` (or `vX.Y.Z-pre`, published as a prerelease)
   on main, and that `CHANGELOG.md` has a `## [X.Y.Z]` section;
2. runs the whole CI again on the tagged commit;
3. pushes the multi-arch image `ghcr.io/biganashvili/toggler` tagged `X.Y.Z`,
   plus `X.Y` and `latest` for a final release, with an SBOM and provenance,
   and signs it with cosign (keyless, through GitHub's OIDC token);
4. pushes the Helm chart to `oci://ghcr.io/biganashvili/charts/toggler` at
   version `X.Y.Z`, with appVersion `X.Y.Z`, and signs it;
5. creates the GitHub release, with the changelog section as its notes, the
   image and chart digests, how to verify them, and the chart package with
   its signature bundle attached.

Nothing is published if any step before it fails.

## Steps

1. On a branch, rename `## [Unreleased]` in `CHANGELOG.md` to
   `## [X.Y.Z] - YYYY-MM-DD`, start a new empty `## [Unreleased]` above it,
   and update the links at the bottom. Merge it.
2. Tag main and push the tag:
   ```sh
   git checkout main && git pull
   git tag vX.Y.Z && git push origin vX.Y.Z
   ```
3. Watch the Release workflow. If it fails before publishing, fix on main,
   delete the tag (`git push origin :vX.Y.Z && git tag -d vX.Y.Z`) and tag
   again. Once an image or chart version is published, don't reuse it:
   release the fix as the next patch version.

## First release only

The packages GitHub creates are private while this repository is. To let
anyone pull them, open each package's settings
(`https://github.com/users/biganashvili/packages/container/toggler/settings`
and `.../container/charts%2Ftoggler/settings`) and set the visibility to
public.

## Versions

Semantic versioning: a major version for breaking changes to the REST API,
the SDK endpoints, configuration, or the chart's values; a minor version for
features; a patch for fixes. The database schema only moves forward:
migrations run at startup and are never undone, so a downgrade needs a
database backup from before the upgrade.
