---
name: certimate-plugin-dev
description: Develop, migrate, test, or release external Go provider plugins for Certimate. Use for certificate deployment, ACME DNS-01, notification, and certificate purge providers, including official and custom market distribution.
---

# Develop a Certimate provider plugin

## Find the source

- In `certimate-workspace`, work on the provider in `plugin-implements/plugin-provider-*`. Each official provider has its own Go module and Git repository. `plugins/` holds the template, development tools, integration tests, and official registry. `certimate/` holds the Core host and `pkg/plugin` protocol.
- Match the provider by `manifest.json` and its `provider_type`. Official repositories and modules use `certimate-go/plugin-provider-<service>-<role>` and `github.com/certimate-go/plugin-provider-<service>-<role>`. The roles for `deploy`, `dns`, `notify`, and `purge` are `deployer`, `acmedns01challenger`, `notifier`, and `purger`. The repository name and `provider_type` serve different purposes. For example, `plugin-provider-apisix-deployer` registers as `apisix`.
- For shared code, inspect the consumers' `.gitmodules` and imports. A shared source repository can be checked out under a provider's `internal/` directory and built as part of its module. Follow `plugin-module-volcengine-certcenter-certmgr` and its consumers for that pattern. Initialize nested submodules if the provider uses them.
- When this skill is installed outside the workspace, use the target host's version of [the Core protocol package](https://github.com/certimate-go/certimate/tree/next/pkg/plugin) and the [provider template](https://github.com/certimate-go/plugins/tree/main/_template). For a third-party repository, read the [independent development guide](references/third-party-development.md).

## Implement and register the provider

1. Start from a working provider of the same capability or copy `_template/`. Resolve both `__PLUGIN_NAME__` and `__ACCESS_TYPE__` throughout the template. Pin a published `github.com/certimate-go/certimate` version compatible with the target host. Use the Go version from the module's `go.mod` and keep local Core overrides in a temporary external `go.work`.
2. Implement `pkg/plugin.Plugin` with `GetMetadata`, `GetConfigSchema`, `Process`, and `PostProcess`. Serve it with `githubplugin.Serve(plugin.ServeConfig(impl))`. Use the pinned SDK as the source of truth for request types and `plugin.ProtocolVersion`. The manifest's `protocol_version` must match the SDK and target host. Declare one capability and keep `provider_type`, `access_provider_type`, `capability`, category, and display-name key consistent with `GetMetadata`. Use `min_core_version` and `max_core_version` if the provider also has a known Core version boundary.
3. Embed the `schema/` directory. Return `schema/config.json` and the flat `schema/i18n/zh.json` and `schema/i18n/en.json` bundles with `plugin.LoadProviderSchema` and `plugin.LoadI18n`. Use the `form/v1` envelope and keep its field names and defaults consistent with the Go decoder. For a new provider, put translation keys under `plugin.<provider_type>.*` and translate the display name and each form key in both locales. Add `plugin.<provider_type>.description` for localized official market descriptions and use `manifest.json` for the fallback.
4. Identify the credential schema owner. To reuse an existing `access_provider_type`, decode that owner's existing field names and return an empty `AccessSchemaJSON`. The owner must be available on the host. For a new credential type, provide `schema/access.json`, load it with `plugin.LoadAccessSchema`, and set the access usage in `manifest.json`. Valid usages are `dns`, `hosting`, `notification`, and `ca`. When adding a connectivity check to the credential owner, implement `plugin.AccessChecker`. The SDK advertises support automatically. Use a read-only probe and return the supported statuses and reason codes without exposing credentials. See APISIX's `access_check.go`.
5. Decode credentials from `AccessConfigJSON` and provider options from `ExtendedConfigJSON`. Use the typed payload below. Return a non-nil `plugin.Result` with exactly the matching result field on success. Pass `ctx` to vendor calls and use the provided logger. Keep credentials, private keys, and tokens out of error messages and logs.

| Capability | `Request` payload | `Result` field | Example under `plugin-implements/` |
| --- | --- | --- | --- |
| `deploy` | `Deploy.CertificatePEM`, `Deploy.PrivateKeyPEM` | `Deploy` | `plugin-provider-apisix-deployer` |
| `dns` | `Dns.Domain`, `Dns.Token`, `Dns.KeyAuth` | `Dns` | `plugin-provider-volcengine-dns-acmedns01challenger` |
| `notify` | `Notify.Subject`, `Notify.Message` | `Notify` | `plugin-provider-discordbot-notifier` |
| `purge` | `Purge.ExpirySeconds` | `Purge` with the completed deletion `Count` | `plugin-provider-volcengine-certcenter-purger` |

For DNS-01, use the host-prepared `recordName` and `recordValue` in `ExtendedConfigJSON`. `recordName` is the effective name after the host applies its CNAME policy. Create the TXT record in `Process`, track the exact record under `ExecutionID`, and remove it in `PostProcess` when the host calls ACME cleanup. Handle a cleanup call after a failed create. For capabilities without cleanup, embed `plugin.NoopFinalizer`. The host gives finalization a separate context and budget, so both methods must honor cancellation.

For purge, use `ExpirySeconds` as the host's expiry threshold, paginate listings, and limit deletions to the intended certificates. Follow the provider's existing behavior for partial failures and confirm a retry handles certificates already removed.

When migrating an existing provider, preserve saved provider and access IDs, JSON fields, defaults, and behavior used by existing workflows. If a DNS provider gets a new canonical ID, put its previous DNS provider ID in `provider_aliases` and verify it still resolves. Core-only migration or registration changes need a concrete compatibility reason.

## Add the provider logo

Every plugin needs a logo. Use the provider's existing artwork. Start with the provider's official website or brand assets, then search the web for a copy you can verify as the provider's logo. If you still can't find a suitable asset, ask the developer for the original file. Do not draw or generate a logo or use a placeholder.

Track the image next to `manifest.json` and set the manifest's `icon` field to its filename, for example `logo.svg`.

## Build and verify through Core

From `certimate-workspace`, select the actual provider path and build into a temporary plugin directory. `make dev` uses `jq` and runs a read-only Go build. It stages the manifest, the executable named by `binary`, and the logo named by `icon`.

```sh
provider_dir="$PWD/plugin-implements/plugin-provider-apisix-deployer"
plugin_root=$(mktemp -d)
core_data=$(mktemp -d)
GOWORK=off go -C "$provider_dir" test -mod=readonly ./...
GOWORK=off go -C plugins run -mod=readonly ./cmd/pluginlint "$provider_dir"
GOWORK=off make -C plugins dev PROVIDER_DIR="$provider_dir" PLUGIN_ROOT="$plugin_root"
CERTIMATE_PLUGIN_DIR="$plugin_root" GOWORK=off go -C certimate run . serve \
    --dir "$core_data" --http 127.0.0.1:8090
```

Build Core's `ui/dist` first if it is missing. Keep package directories and binaries free of group or world write permissions. `pluginlint` is the official source preflight and checks the repository/module name, icon, schemas, and translations. The running host checks the protocol, loads the providers, and watches the plugin directory. Re-run `make dev` against the same directory when testing hot reload.

Use the relevant host-to-plugin test under `plugins/integration/` or `certimate/internal/pluginhost/`. Read the selected test's prerequisites. `CERTIMATE_PLUGIN_WORKSPACE` points at the workspace with standalone providers. Some suites require a Linux Core binary and Docker. In an isolated host or test fixture, verify the workflow's observable result and a relevant error or recovery path. For a schema change, check the capability picker, translated form, and saved values in the running UI. For DNS or purge, check which records or certificates remain after cleanup. Report the scenarios that ran and any skips.

## Publish an authorized release

For official providers, copy the [provider CI template](assets/github-actions/official-provider-ci.yml) to `.github/workflows/ci.yml` and the [provider release template](assets/github-actions/official-provider-release.yml) to `.github/workflows/release.yml`. Official CI requires a runtime icon. Give `binary` an `.exe` suffix for the Windows targets. In the workspace, read `plugins/docs/release-contract.md` for repository settings. [Official release contract](https://github.com/certimate-go/plugins/blob/main/docs/release-contract.md)

Merge the source PR with the new manifest version into the provider's protected `main`. `make release-provider REPOSITORY=certimate-go/plugin-provider-<service>-<role> VERSION=X.Y.Z` from `plugins/` requests the release with `vX.Y.Z-detach`. `DRY_RUN=1` previews the resolved commit and tag. The provider workflow builds eight platform ZIPs and creates the immutable `vX.Y.Z` tag with `build/release.json`. The registry workflow opens a PR for `registry/<provider_type>/vX.Y.Z.json`. After that PR merges, the publication workflow updates the signed index. Verify the released version through the official market when publication is in scope.

For an independently maintained market, use the bundled workflow to put the platform ZIPs under `build/` in the Git tree of the release tag. The catalog pins the release commit so a compatible Core can download the ZIPs from the repository. [Third-party workflows and verification steps](references/third-party-development.md#add-github-actions-and-release-the-plugin)
