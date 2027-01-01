# Release artifacts

Find the files of a release, and check their signatures before you use them.
The [release page](https://github.com/robertherbaugh/kudurru/releases) has the files and the release notes of each version.

## Container images

The images are for `linux/amd64` and `linux/arm64`.

| Image | Use |
|---|---|
| `ghcr.io/robertherbaugh/kudurru:0.2.0` | The server. It has no shell and runs as uid 65532. |
| `ghcr.io/robertherbaugh/kudurru:0.2.0-debug` | The same server with a BusyBox shell |
| `ghcr.io/robertherbaugh/kudurru:0.2.0-hostnetwork` | For the [host network](docker.md#host-networking) |
| `ghcr.io/robertherbaugh/kudurru-dnsdist:2.1.4-k0.2.0` | The dnsdist edge |
| `ghcr.io/robertherbaugh/kudurru-keepalived:2.4.3-k0.2.0` | The keepalived supervisor for a virtual IP |

A release moves the tag `latest`. A release candidate has the suffix `-rc.<N>` and does not move it.
For production, use a version number, not `latest`.

## Files on the release page

| File | Content |
|---|---|
| `kudurru_<version>_<os>_<arch>.tar.gz` | The program for Linux and macOS |
| `.deb`, `.rpm`, `.apk` | [Linux packages](docker.md#linux-packages-and-systemd) with a systemd service |
| `kudurru_<version>_compose.tar.gz` | The Compose files |
| `kudurru-agent` as `.deb` and `.rpm` | The [agent](device-agent.md) for laptops with Linux |
| `kudurru-agent_<version>_<os>_<arch>` as `.tar.gz` or `.zip` | The program of the agent. The files for macOS and Windows are a preview. |
| `kudurru-agent_<version>_windows_<arch>_unsigned.msi` | The Windows installer of the agent (preview). `checksums-installers.txt` has its checksum. |
| `crds.yaml`, `install.yaml` | The Kubernetes manifests |
| `*.sbom.json` | The software bill of materials of each file |
| `checksums.txt` | The SHA-256 checksum of each file, with a signature |

The Helm charts are at `oci://ghcr.io/robertherbaugh/charts/kudurru` and `oci://ghcr.io/robertherbaugh/charts/kudurru-crds`.

## Verify an image

Install [cosign](https://docs.sigstore.dev/cosign/system_config/installation/), then run:

```sh
cosign verify --new-bundle-format=false ghcr.io/robertherbaugh/kudurru:0.2.0 \
  --certificate-identity-regexp '^https://github\.com/robertherbaugh/kudurru/\.github/workflows/publish\.yml@refs/heads/release(-candidate)?$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The command prints the verified signature. If it fails, do not use the image.
Without `--new-bundle-format=false`, cosign 3 does not find the signature and shows `no matching signatures exist`.

## Verify a downloaded file

Download the file, `checksums.txt`, `checksums.txt.pem` and `checksums.txt.sig` into one directory.

1. Check the signature of the list of checksums:

   ```sh
   cosign verify-blob --certificate checksums.txt.pem --signature checksums.txt.sig \
     --certificate-identity-regexp '^https://github\.com/robertherbaugh/kudurru/\.github/workflows/publish\.yml@refs/heads/release(-candidate)?$' \
     --certificate-oidc-issuer https://token.actions.githubusercontent.com \
     checksums.txt
   ```

2. Check the files:

   ```sh
   sha256sum --check --ignore-missing checksums.txt
   ```

The result for each file is `OK`.

A different workflow adds the Windows installers some minutes after the other files.
For them, use `checksums-installers.txt` with its `.pem` and `.sig` files, and write `agent-installers` in place of `publish` in the command.
