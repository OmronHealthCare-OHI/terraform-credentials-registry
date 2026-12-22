# terraform-credentials-registry

Log in to the private Terraform registry at `registry.connectstudios.com` with the AWS identity you already have.

> **Not usable yet.** The first release is being built.

This repository will hold:

- **A Terraform credentials helper.** Terraform calls it when it needs to log in to the registry. The helper proves who you are with a signed AWS request that is valid for at most 15 minutes. It stores nothing on disk.
- **A GitHub Actions setup action.** It installs the helper in a workflow and configures Terraform to use it.

The helper only answers for the registry's own hosts, never for other registries.
