# Develop and distribute a third-party Certimate plugin

## Set up the Go module

Use your own repository and module path. For local installation, the plugin can live at the module root or in a package directory. If you plan to use the bundled custom market workflow, put `go.mod` at the repository root and each provider package in a top-level directory named exactly like its `provider_type`. The workflow scans `*/manifest.json` and uses both the directory name and `provider_type` to construct release metadata.

```text
my-certimate-plugins/
├── go.mod
├── go.sum
└── my-provider/
    ├── main.go
    ├── server.go
    ├── manifest.json
    ├── logo.svg
    └── schema/
        ├── config.json
        └── i18n/
            ├── en.json
            └── zh.json
```

Copy a provider of the same capability or start with the [provider template](https://github.com/certimate-go/plugins/tree/main/_template). Initialize the module with `go mod init` if it is new. Pick a published Core version that matches the target host's protocol, add it with `go get github.com/certimate-go/certimate@<version>`, then run `go mod tidy`. Check the Go version required by the selected module pin. Build and test with `GOWORK=off` to confirm the repository resolves its own dependencies.

Add the [provider logo](../SKILL.md#add-the-provider-logo) and declare it in `manifest.json`.

For an unpublished Core API, create an external workspace for the local build. Set `module_dir` and `core_dir` to absolute paths before running these commands.

```sh
plugin_workspace=$(mktemp -d)
go -C "$plugin_workspace" work init "$module_dir" "$core_dir"
GOWORK="$plugin_workspace/go.work" go -C "$module_dir" test ./...
```

Use the same `GOWORK` for the local binary build while testing the unpublished API. Keep the published pin in `go.mod` and check the normal release build separately.

## Load the local plugin

Set `provider_dir` to the absolute path to the package containing `manifest.json` and `main.go`. Set the manifest's `binary` field to the executable filename. The following commands build a host-native plugin into an empty directory. They work for the module root and the top-level package layout.

```sh
manifest="$provider_dir/manifest.json"
provider_type=$(jq -er '.provider_type' "$manifest")
binary=$(jq -er '.binary' "$manifest")
icon=$(jq -er '.icon | strings | select(length > 0)' "$manifest")
plugin_root=$(mktemp -d)
package_dir="$plugin_root/$provider_type"
mkdir -m 755 "$package_dir"
GOWORK=off go -C "$provider_dir" build -mod=readonly -o "$package_dir/$binary" .
chmod 755 "$package_dir/$binary"
cp "$manifest" "$package_dir/manifest.json"
cp "$provider_dir/$icon" "$package_dir/$icon"
```

Start the target Core with `CERTIMATE_PLUGIN_DIR="$plugin_root"` and a separate test data directory. Check Core's startup logs for load failures. Create or select the matching credential in the application, then run a workflow using the new provider. Verify the downstream result against a test service or local fixture and exercise a relevant failure case. For a changed form, check the labels and saved values in Core.

## Add GitHub Actions and release the plugin

1. Copy [ci.yml](../assets/github-actions/ci.yml) and [release.yml](../assets/github-actions/release.yml) to your `.github/workflows/` directory. These are the custom market wrappers for the top-level provider package layout above. The release workflow pins a revision of the shared tooling that supports this layout.
2. Set the provider's `version` in `manifest.json` and use a `binary` name ending in `.exe`. The bundled workflow builds Linux and macOS for amd64 and arm64, plus Windows for amd64. If you change the build matrix, match the ZIP names, manifest entries, and checksums to the generated catalog details.
3. Publish by merging to `main`. The **Release plugin** workflow builds the ZIPs and commits them to `build/` in the Git tree tagged `<provider_type>/vX.Y.Z`. The workflow pushes the version tags and the catalog commit on `main` together. Allow the repository's Actions token to create the tags and push to `main`. To retry a failed run, dispatch the workflow from the latest `main`. To switch a previously published plugin to this workflow, bump `version` and keep its previous tag and download available for older catalogs.
4. Check that the public catalog has `index.json`, `market/details/`, and any referenced icons. Each detail's `release.commit` must pin the commit at the release tag. Check that `release.assets` names the ZIPs under `build/` in that commit and that the stored SHA-256 checksums match. Preserve existing detail files and tags while cached indexes may still refer to them.

## Verify installation from the custom market

Use a Core build that supports `release.commit` for custom markets. Sign in as a superuser and open **Plugins → Manage markets**. Add the public GitHub repository URL. Select that source, install the new version, and run the same workflow you used for local verification. If updating a version, start with the previous release from the same source and verify the existing credential and workflow still work after updating. Core tracks the source of each installation, so use a fresh host or a plugin ID without a conflicting installation when validating a new market.
