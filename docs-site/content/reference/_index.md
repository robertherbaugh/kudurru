---
title: Reference
description: Generated from the code, so it describes the build you are reading about. `make docs-gen` regenerates every page here and CI fails when one is stale.
weight: 40
---

| Reference | Generated from |
|---|---|
| [Settings](configuration.md) | the settings metadata table, `internal/config/schema.go` (`kudurru config schema`) |
| [CRDs](crds/_index.md) | the OpenAPI v3 schemas of `deploy/kustomize/crd/bases` (`make manifests`) |
| [CLI](cli.md) | the `kudurru` command tree (`kudurru --help`) |
| [Agent CLI](agent-cli.md) | the command table of the agent for laptops, `ee/agent/cli` (`kudurru-agent --help`) |
| [REST API](api/_index.md) | the OpenAPI document `api/openapi.json` (`make openapi`) |
