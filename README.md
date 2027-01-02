# terraform-credentials-registry

Lets Terraform download modules, and [Composer](#for-composer) PHP packages, from
the private registry at `registry.connectstudios.com`, using the AWS identity you
already have. There is no password or token to manage.

It is a [Terraform credentials helper](https://developer.hashicorp.com/terraform/cli/config/config-file#credentials-helpers)
and a GitHub Actions action that sets it up. A second action
[publishes modules](#publishing-a-module) and [PHP packages](#publishing-a-php-package)
to that registry.

## In GitHub Actions

Sign in to AWS first, then run this action before `terraform init`:

```yaml
permissions:
  contents: read
  id-token: write # to sign in to AWS

steps:
  - uses: actions/checkout@v7
  - uses: aws-actions/configure-aws-credentials@v6
    with:
      role-to-assume: <your workflow's role>
      aws-region: eu-west-1
  - uses: OmronHealthCare-OHI/terraform-credentials-registry@1
  - run: terraform init
```

- The role needs no extra permissions. Its AWS account must be on the registry's list.
- The action builds the helper from the source at the version you use, so it needs Go. If the runner has no Go, the action sets it up.
- With `hashicorp/setup-terraform`, run this action after it.
- Linux and macOS runners only.

### In a job without an AWS role

A job that only validates or tests often has no AWS role. Use the registry's
reader role there. Every workflow in Luscii and OmronHealthCare-OHI may use it,
and it can do nothing in AWS except log in to the registry:

```yaml
  - uses: aws-actions/configure-aws-credentials@v6
    with:
      role-to-assume: arn:aws:iam::988492303533:role/services/shared-terraform-registry/omron-eu-prd-terraform-registry-reader
      aws-region: eu-west-1
  - uses: OmronHealthCare-OHI/terraform-credentials-registry@1
```

The job still needs `id-token: write`.

## On your laptop

1. Download the helper. This is for a Mac with Apple silicon; the other files end in `darwin_amd64`, `linux_amd64` and `linux_arm64`.

   ```bash
   curl -fsSL https://github.com/OmronHealthCare-OHI/terraform-credentials-registry/releases/latest/download/terraform-credentials-registry_darwin_arm64.tar.gz | tar -xz
   ```

2. Install it, with the AWS profile you want to log in with:

   ```bash
   ./terraform-credentials-registry --profile <profile> install
   ```

This copies the helper to `~/.terraform.d/plugins` and adds it to
`~/.terraformrc`, or to the file in `TF_CLI_CONFIG_FILE`. You can delete the
download afterwards. To upgrade, do the same again.

Without `--profile`, the helper uses whichever AWS credentials are active.

### For an AI assistant

The registry is also an MCP server: an assistant can find our modules there and
read how to use them. It needs the helper with a profile. Did you install it
without one? Installing again doesn't change that. Add the profile to the block in
`~/.terraformrc` yourself:

```hcl
credentials_helper "registry" {
  args = ["--profile", "<profile>"]
}
```

Then add the server. In Claude Code:

```bash
claude mcp add-json --scope user terraform-registry '{"type": "http", "url": "https://registry.connectstudios.com/mcp", "headersHelper": "~/.terraform.d/plugins/terraform-credentials-registry headers registry.connectstudios.com"}'
```

In Codex, in `~/.codex/config.toml`:

```toml
[mcp_servers.terraform-registry]
url = "https://registry.connectstudios.com/mcp"
http_headers_helper = "/Users/<you>/.terraform.d/plugins/terraform-credentials-registry headers registry.connectstudios.com"
```

The assistant runs `headers` when it connects, and again when the login has
expired. It logs in with the profile that `install` saved for Terraform. Don't
rely on AWS keys in your environment: Claude Code can hide those from the command.

### For Composer

The registry also has PHP packages. The first time:

1. Install the helper, as above.
2. Add the registry to your project's `composer.json`, if it isn't there yet:

   ```json
   {
     "repositories": [
       { "type": "composer", "url": "https://registry.connectstudios.com/composer" },
       { "type": "composer", "url": "https://repo.packagist.org", "exclude": ["luscii/*", "omron/*"] },
       { "packagist.org": false }
     ]
   }
   ```

   The last two lines keep Composer from looking for our packages on Packagist.
   Anyone can publish a package there, also under a name that our registry doesn't
   have yet, or that you mistyped.

After that, sign in to AWS and put the helper in front of any command that runs
Composer, also if that is a script:

```bash
~/.terraform.d/plugins/terraform-credentials-registry composer -- composer install
```

The command gets a login in the variable `COMPOSER_AUTH`. Logins that are already
in there stay. Everything else works as if you ran the command yourself, such as
its exit code and Ctrl+C. You only need the helper when Composer contacts the
registry, not for `composer dump-autoload`.

- **It logs in with the profile that `install` saved,** or with the one in `--profile`: `… --profile <name> composer -- composer install`. Without either, it uses the active AWS credentials.
- **The login works for 15 minutes,** and isn't shown or saved. If a download takes longer, run the command again.
- **It works for production and `test`.** For `test`, use `https://registry.test.connectstudios.com/composer` in `composer.json`.
- **Don't run a command that prints its environment.** While it runs, other programs of your own user can read the login too.

**In a container,** Composer only sees the login if you pass the variable on. With
Docker Compose, add `COMPOSER_AUTH` to the service's `environment`, without a
value. The container's settings then hold the login until you remove the
container, so use `docker compose run --rm`. And `docker compose config` shows it.

**When you build an image,** pass it on as a secret. A build argument would stay in
the image:

```yaml
services:
  app:
    build:
      context: .
      secrets: [composer_auth]
secrets:
  composer_auth:
    environment: COMPOSER_AUTH
```

```dockerfile
# syntax=docker/dockerfile:1
RUN --mount=type=secret,id=composer_auth,env=COMPOSER_AUTH composer install
```

```bash
~/.terraform.d/plugins/terraform-credentials-registry composer -- docker compose build
```

### For Checkov

If Checkov downloads external modules itself, it doesn't use Terraform's login.
It then skips the modules from our registry, **and still passes**. Let Terraform
download them first. Checkov then reads ours from disk, and still downloads
public modules itself:

```bash
terraform -chdir=<folder> init -backend=false &&
  CHECKOV_EXPERIMENTAL_TERRAFORM_MANAGED_MODULES=true DOWNLOAD_EXTERNAL_MODULES=true pre-commit run checkov --all-files
```

- **Pin our modules to an exact version,** like `version = "2.0.3"`. With a range like `~> 2.0`, Checkov doesn't recognise the module that Terraform downloaded, and skips it.
- **Let Checkov scan that same folder,** with `-d <folder>` in the hook. If it scans the whole repository, it doesn't find the modules and skips them.
- **The setting is experimental.** A Checkov upgrade can change it, so test it again then.
- **Don't use Checkov's `TF_REGISTRY_TOKEN`.** Checkov sends that token to every registry it downloads from, `registry.terraform.io` too.

In a workflow, run the action first. Make this the last command of its step, so
that the step also fails when `terraform init` does.

## Publishing a module

A module repository of Luscii or OmronHealthCare-OHI publishes each of its
releases with this workflow:

```yaml
name: Publish
on:
  release:
    types: [published]

permissions: {}

jobs:
  publish:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      id-token: write # to log in to the registry
    steps:
      - uses: actions/checkout@v7
      - uses: OmronHealthCare-OHI/terraform-credentials-registry/publish@1
```

`OmronHealthCare-OHI/terraform-null-label` with the tag `1.2.0` then becomes
version 1.2.0 of `registry.connectstudios.com/omron/label/null`. Luscii's modules
start with `luscii/`.

- **The repository is called `terraform-<system>-<name>`,** and the tag is the version, without a `v`.
- **Only what is committed is published.** Leave files out with `export-ignore` in `.gitattributes`. `export-subst` has no effect.
- **A published version never changes.** Running the job again is safe: it stops when the tag is no longer a full release, or is on another commit. To correct a version, release a new one.
- **Pre-releases and template repositories** aren't published.
- **The description and topics** come from the repository's page on GitHub.

If the registry refuses the module, the job fails and says why. "Not authorized
to perform sts:AssumeRoleWithWebIdentity" means that the job doesn't run on a
version tag, or not in a `terraform-*` repository.

| Input | Default |
|---|---|
| `stage` | `production`; the other one is `test` |
| `module` | `<name>/<system>` from the repository's name |
| `package` | none; the name of a [PHP package](#publishing-a-php-package), to publish that instead |
| `version` | the tag the job runs on |
| `directory` | the whole repository |

## Publishing a PHP package

The same action publishes a package for Composer.

1. **Arrange the role first.** The registry has one for each package, and only lets the package's own repository use it. Add it [in the registry](https://github.com/OmronHealthCare-OHI/shared-terraform-registry#php-packages).
2. Add this workflow to the package's repository:

   ```yaml
   name: Publish the PHP package
   on:
     release:
       types: [published]

   permissions: {}

   jobs:
     publish:
       # Not for the releases of other packages in this repository.
       if: startsWith(github.event.release.tag_name, 'php-')
       runs-on: ubuntu-latest
       permissions:
         contents: read
         id-token: write # to log in to the registry
       steps:
         - uses: actions/checkout@v7
         - uses: OmronHealthCare-OHI/terraform-credentials-registry/publish@1
           with:
             package: luscii/demo
             directory: php
   ```

3. Publish a release with the tag `php-1.2.0`. It becomes version 1.2.0 of `luscii/demo`.

- **Every version is final.** To correct one, release a new one. Running the job again is safe, as it is for a module.
- **`package` is the `name` in `composer.json`.** It starts with `luscii/` for a repository of Luscii, and with `omron/` for one of OmronHealthCare-OHI.
- **`directory` is the folder with `composer.json`.** Leave it out when that is the root of the repository.
- **The version is three numbers.** Leave `version` out of `composer.json`. If it's there, it has to be the same.
- **`composer validate` has to pass.** Warnings are fine, errors aren't: one wrong version constraint would stop Composer from reading the package's other versions too. The runner needs Composer, which GitHub's Ubuntu runners have. Nothing from the package is run.
- **The job can't use a GitHub Environment.** The registry then can't see which tag it runs on, and refuses the login.

## When it doesn't work

| Terraform or Composer says | Usually |
|---|---|
| `401 Unauthorized` | You aren't signed in to AWS, your session has expired, or the profile in `~/.terraformrc` is wrong |
| `403 Forbidden` | Your AWS account isn't on the registry's list |

Terraform and AI assistants don't show why the helper failed. To see that, run it
yourself:

```bash
~/.terraform.d/plugins/terraform-credentials-registry --profile <profile> token registry.connectstudios.com >/dev/null
```

No output means that it can log in with that profile, unless the session has
expired. Without `>/dev/null` it prints a token, for other tools that need one.
Treat that as a password: it is valid for 15 minutes. Only give it to a tool that
sends it to our registry and nowhere else.

## How it works

Terraform runs the helper for every registry it uses. For ours, the helper signs
an AWS `sts:GetCallerIdentity` request and gives that to Terraform as the token.
The registry sends the request to AWS and learns which account signed it.

- **The token only works for our registry**, because the registry's host is part of what is signed.
- **For any other registry the helper answers that it has no login.** Otherwise it would show them who you are in AWS.
- **Your AWS keys never leave your machine**, and the helper stores nothing.

## Development

```bash
go test ./...
```

Some tests run the real Terraform or Composer, and are skipped when there is none.
In CI they always run.

A merge to `main` updates the draft release. Publishing it builds the archives,
attaches them, and then moves the tags `1`, `1.x` and `latest`. A tag never moves
back: a fix for an older version only moves the tags of its own line.
