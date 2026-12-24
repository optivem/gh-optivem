# Cloud setup (Google Cloud Run + Neon)

A repo scaffolded by `gh optivem init` runs its commit stage and Docker Compose acceptance gates out of the box. Three stages deploy to Google Cloud Run and need the one-time setup described here:

| Workflow | Trigger | What it does |
|---|---|---|
| `acceptance-stage.yml` | manual | Cloud acceptance: deploys the stub and real stacks to Cloud Run, runs the acceptance suites, and creates the release candidate (`v<x.y.z>-rc.N`). |
| `qa-stage.yml` | manual | Deploys an RC to QA and runs the smoke tests. |
| `qa-signoff.yml` | manual | Approves or rejects the RC deployed to QA. |
| `prod-stage.yml` | manual | Deploys the latest QA-approved RC to production, publishes the release (`v<x.y.z>`) and bumps the patch version. |

Until you finish this guide, those stages fail at their first GCP step, and `init` skips verifying them (see [Troubleshooting](#troubleshooting)).

The setup is scripted, and gh-optivem carries the scripts: your repo holds no copy of them. Each command runs the script gh-optivem bundles from a fresh temp folder, against the repo of the system you select (`view-all` and `teardown-all`: the current repo), using its `cloud.yaml` and local hooks. Terraform state is remote, so nothing is kept locally:

- `gh optivem cloud setup` runs `setup-gcp.sh`, which creates everything below.
- `gh optivem cloud teardown` runs `teardown-gcp.sh`, which removes it all again.
- `gh optivem cloud view-all` runs `view-everything.sh`, which lists every GCP project (with its Cloud Run services, Artifact Registry repositories, secret names and buckets), the GCP projects awaiting deletion, and every Neon project with its branches and databases, for the whole account, not only this repo's. It is read-only and exits non-zero when a section could not be read.
- `gh optivem cloud teardown-all` runs `teardown-everything.sh`, which deletes every active GCP project (the Terraform state project included) and every Neon project of the whole account, not only this repo's. It is a dry run by default, listing what it would delete; `gh optivem cloud teardown-all --execute` lists them again and deletes only after you type `delete everything`. GCP projects are restorable for 30 days (`gcloud projects undelete <id>`); Neon projects are deleted for good.
- `gh optivem cloud domains` runs `setup-custom-domains.sh`, multitier flavors only (see [Custom domains](#custom-domains-optional-multitier-only)).
- `gh optivem cloud settings --env <environment>` prints that environment's `cloud.yaml` settings; the pipelines read them through it (see [cli-reference.md](cli-reference.md#cloud-setup-cloud)).

`setup`, `teardown` and `domains` first ask which system to work on, every time and with no default: a workspace repo that has a `cloud.yaml`, or, without a workspace, the current repo. Pass `--system <name>` (the repo's folder name) to answer for scripts; with no terminal it is required, and `--yes` does not skip it. The chosen repo is used whatever folder you are in. An empty answer stops the command before anything is created or deleted.

Arguments after the command go to the script (`gh optivem cloud setup --yes`), and so do environment variables (`FLAVORS=multitier-java gh optivem cloud setup`). The scripts use Terraform configuration and helper scripts (`terraform/`); the bundled [`terraform/README.md`](../internal/scaffolding/cloudsetup/bundle/terraform/README.md) is the deep reference for naming, state, cost and troubleshooting.

Run every `gh` command below from the root of the repo that holds `acceptance-stage.yml`; `gh optivem cloud setup`, `teardown` and `domains` ask which system, so they work from any folder. With a workspace, the repo must have a `cloud.yaml` before it is offered (for example just `system: <name>`, see [step 2](#2-choose-the-system-name)), also to tear down a system set up earlier without one.

So that the environment cannot override your choice, those three commands drop the git variables (`GIT_DIR`, `GIT_WORK_TREE`, ...) and stop with an error when `GH_REPO`, `REPO`, `PROJECT_ID`, `MAIN_PROJECT_ID`, `SYSTEM`, `SYSTEM_NAME`, `REGION` or `CLOUD_SETTINGS_FILE` is set, or when `--config` / `$GH_OPTIVEM_CONFIG` names a file outside the chosen repo.

## 1. Prerequisites

**Accounts**

- A **Google Cloud account with an active billing account.** The script creates the GCP project for you. You don't create one by hand. If no billing account is found, the script stops and points you at <https://console.cloud.google.com/billing>.
- A **Neon account** (the free plan is enough): <https://console.neon.tech>.
- **GitHub CLI logged in** to an account that can set variables on the repo.

**Tools**: `bash`, `gcloud`, `gh`, `jq`, `terraform`, `node` (with `npx`) and `openssl`. The script checks for the first four and prints an install command for your OS. Neon's CLI, `neonctl`, doesn't need installing: the scripts run a pinned version through `npx` if it's missing.

The scaffold does **not** ship a devcontainer. If you'd rather not install the tools, shop's devcontainer (`.devcontainer/` in [optivem/shop](https://github.com/optivem/shop)) pins all of them. You can copy it into your repo yourself.

**Log in** (once per machine):

```bash
gh auth login
gcloud auth login --no-launch-browser
npx -y neonctl login          # or: export NEON_API_KEY=<key>  (Neon console → Account settings → API keys)
```

If your Neon account belongs to several organizations, the script asks you to choose one. Set `NEON_ORG_ID=<org-id>` before running it.

The two GitHub secrets the cloud stages use, `GHCR_TOKEN` and `WORKFLOW_TOKEN`, were already set by `init`. `setup-gcp.sh` checks they exist and tells you if one is missing.

## 2. Choose the system name

Everything the script creates is named after a **system name**. That includes the GCP project (`<system>-<6 hex>`), the Neon project (`<system>`), the secrets (`<system>-db`, …) and every Cloud Run service (`<system>-<architecture>-<language>-<stage>[-<role>]`).

By default, the name comes from the **GitHub repo name**, not from `init --system-name`. The repo name is lowercased, every character other than `a-z`, `0-9` and `-` becomes `-`, and the result is cut to 14 characters. To override it, set `system` in a `cloud.yaml` in the repo root (4–14 characters: lowercase letters, digits and hyphens, starting with a letter and not ending with a hyphen), and commit it:

```yaml
system: bookshop
```

Without a workspace, `cloud.yaml` is optional; with one, the repo needs it to be offered. It also sets the database, sign-in, region, kill-switch amount, Cloud Run sizes and custom domains; every key and its default is under [Cloud settings](../internal/scaffolding/cloudsetup/bundle/terraform/README.md#cloud-settings-cloudyaml).

**Keep it short.** Cloud Run limits service names to 49 characters, and the longest name is the production frontend:

| Your flavor (`architecture`/`language` inputs in `.github/workflows/acceptance-stage.yml`) | Max system name |
|---|---|
| multitier + typescript | **8** |
| multitier + dotnet | **12** |
| multitier + java, any monolith | 14 |

`init` warns when the name derived from your repo is over 8 characters. Terraform also warns at plan time. Neither is an error: the first deploy that hits the limit fails with the offending service name (see [Troubleshooting](#troubleshooting)).

**Choose the name once.** Re-runs of `setup-gcp.sh` must use the same name, so keep `system` in `cloud.yaml` unchanged. Otherwise Terraform plans to replace the project. Changing the name later means a teardown and a fresh setup (see [Troubleshooting](#troubleshooting)).

## 3. Run `gh optivem cloud setup`

```bash
gh optivem cloud setup            # asks which system; add --yes to apply plans that change or delete resources without asking
```

Optional environment variables:

- `FLAVORS`: the `<architecture>-<language>` flavors to create Neon databases for, for example `multitier-java`; default all six.
- `BILLING_KILL_SWITCH_AMOUNT`: a whole number; overrides `cloud.yaml`'s `kill-switch-amount` (default `5`) for this run. See [Cost](#7-cost-and-the-billing-kill-switch).
- `KC_ADMIN_PASSWORD`: the Keycloak admin password. If you don't set it, one is generated.

The script is idempotent. Re-run it to resume after a failure or to restore billing.

**Sign-in.** The Keycloak items below (its secrets, its database, the Keycloak service) apply only to a system with sign-in: one with a `docker/keycloak/Dockerfile`. A repo scaffolded from the template has none.

It creates the following:

- **A Terraform state project** per Google account (`tfstate-<random>`, labelled `purpose=terraform-state`), with a versioned bucket `gs://<state-project>-tfstate`. This repo's state is stored under the prefix `<owner>/<repo>`. Every system you set up from the same Google account shares this project. Teardown keeps it.
- **The GCP project** `<system>-<6 hex>`, linked to your billing account. It contains:
  - the required APIs (Cloud Run, Secret Manager, IAM, billing and budgets, Pub/Sub, Cloud Functions, Cloud Build, Eventarc, Artifact Registry, Storage);
  - **Workload Identity Federation**: a pool and a GitHub OIDC provider that only accepts tokens from **this repo**, plus a `github-deployer` service account (Cloud Run admin, service account user, secret accessor) that the workflows impersonate (no JSON keys);
  - a `runtime` service account that the Cloud Run services run as;
  - three **Secret Manager** secrets, `<system>-db` (Neon credentials), `<system>-keycloak-admin-password` and `<system>-monolith-client-secret`. Their values are written by the script, never by Terraform;
  - the **billing kill-switch**: a budget, a Pub/Sub topic and a Cloud Function.
- **A Neon project** named `<system>` in `aws-us-east-2`, with one database per stack and stage, plus `<system>_keycloak` with sign-in.
  - *Note:* by default the script creates the databases of all six flavors (`<sys>_{multitier,monolith}_{java,dotnet,typescript}_{real,stub,qa,production}`), not only yours. The extra ones are empty and harmless; `FLAVORS` narrows them.
- **GitHub repo variables:**

| Variable | Value |
|---|---|
| `GCP_PROJECT_ID` | the new project's ID |
| `GCP_REGION` | `us-central1` (the Terraform default) |
| `GCP_WORKLOAD_IDENTITY_PROVIDER` | the WIF provider's resource name |
| `GCP_SERVICE_ACCOUNT` | the `github-deployer` service account's email |
| `SYSTEM_NAME` | the system name |

When it finishes, the script prints a "Next steps" hint naming `<architecture>-<language>-acceptance-stage.yml`. That's the naming of a repo that holds several flavors. In a scaffolded repo the file is `acceptance-stage.yml`.

## 4. Run the cloud acceptance stage, then make the GHCR packages public

Cloud Run pulls your images from GHCR **anonymously**, so every image it deploys must be a **public** package:

- your app images (`ghcr.io/<owner>/<repo>/...`), pushed by the commit stage;
- the shared images the cloud acceptance stage builds on its first run: `<repo>/greeter-db-migrate` and `<repo>/greeter-stubs`, named after the template (a system with sign-in builds its Keycloak image too).

The shared images don't exist until the first run, so the order is:

1. Start the cloud acceptance stage:

   ```bash
   gh workflow run acceptance-stage.yml                      # latest commit-stage images
   gh workflow run acceptance-stage.yml -f commit-sha=<sha>  # or a specific commit
   ```

2. If any package is private, the **Check Images Are Publicly Pullable** step fails and names each one.
3. Make each named package public: open the package on GitHub (your profile or org → **Packages**), then **Package settings → Danger Zone → Change visibility → Public**.
   - *Unverified:* the fix link the step prints has the form `https://github.com/orgs/<owner>/packages/...`. For a repo under a personal account, the settings page is probably under `https://github.com/users/<owner>/packages/container/<package>/settings` instead. Going through **Packages** on your profile always works.
   - Packages in a public repo may already be public, because new packages can inherit the repo's visibility. The check step tells you either way.
4. Re-run the stage.

A green run deploys the acceptance (`stub`) and E2E (`real`) environments (and, with sign-in, the shared Keycloak), and creates the release candidate `v<x.y.z>-rc.N`.

## 5. QA, QA sign-off, production

Every step is manual:

```bash
gh workflow run qa-stage.yml                           # deploys the latest RC to QA (or: -f version=v1.0.0-rc.1)
gh workflow run qa-signoff.yml -f result=approved      # or result=rejected; signs off the RC currently in QA
gh workflow run prod-stage.yml                         # deploys the latest QA-approved RC, publishes v<x.y.z>, bumps the patch version
```

QA and production each get their own Cloud Run services and database. With sign-in, all environments also share one Keycloak service (`<system>-keycloak`), with one realm per stage.

`init` has already created the bare GitHub environments `acceptance`, `qa` and `production`. Add protection rules to them (for example, required reviewers on `production`) if you want them.

## 6. Add production users in Keycloak (systems with sign-in only)

Skip this step if your system has no `docker/keycloak/Dockerfile`, as a repo scaffolded from the template has none. The production realm has no test users. Add real users in the Keycloak admin console:

```bash
PROJECT=$(gh variable get GCP_PROJECT_ID); REGION=$(gh variable get GCP_REGION); SYSTEM=$(gh variable get SYSTEM_NAME)
gcloud run services describe "$SYSTEM-keycloak" --region "$REGION" --project "$PROJECT" --format='value(status.url)'   # Keycloak URL
gcloud secrets versions access latest --secret="$SYSTEM-keycloak-admin-password" --project="$PROJECT"             # admin password
```

Open `<keycloak-url>/admin/`, log in as `admin`, switch to your production realm (`shop-prod` in a system made from optivem/shop), and add users under **Users**.

## 7. Cost and the billing kill-switch

- **About $0 a month in normal use.** Every service scales to zero (min instances 0, max 1–2). Every cloud stage is manual, and the cloud acceptance cron in `acceptance-stage.yml` is commented out. Images are pulled from public GHCR, so nothing is stored in Artifact Registry except the kill-switch's own build image. Neon is billed separately, on its free plan.
- **The kill-switch** caps the worst case. A budget on the project, set at `cloud.yaml`'s `kill-switch-amount` or `BILLING_KILL_SWITCH_AMOUNT` (default `5`, in your billing account's currency), triggers a Cloud Function that **unlinks the project from billing** once the month's cost passes the budget. Budget data lags usage by hours, so the cost can overshoot by a few cents. After that, Cloud Run stops serving and the cloud stages fail until billing is restored.
- **Warning emails** go to the billing account's admins at 50%, 80% and 100% of that budget; only a cost over the full budget unlinks billing. Cost data lags usage by hours, so an email can arrive late. For a project you set up earlier, re-run `gh optivem cloud setup` to get the 50% and 80% emails.
- **To restore billing**, re-run `gh optivem cloud setup` and confirm the billing change (or pass `--yes`). Raise the limit first (`BILLING_KILL_SWITCH_AMOUNT=10 gh optivem cloud setup`) or wait for the next month. Otherwise the next budget notification unlinks billing again.
- **What would start costing money:** uncommenting the hourly cron in `acceptance-stage.yml` (it uses up the Cloud Run free tier within days, and then the kill-switch fires), `min-instances ≥ 1`, or "CPU always allocated" billing.

Details are in the Cost section of the bundled [`terraform/README.md`](../internal/scaffolding/cloudsetup/bundle/terraform/README.md#cost).

## 8. Alternative: QA and production on Docker Compose

`.github/workflows/_qa-stage.yml` and `_prod-stage.yml` each contain an inactive block, `# === Docker Compose deploy (inactive) ===` … `# === End of Docker Compose deploy ===`. To deploy QA or production with Docker Compose instead of Cloud Run:

1. Delete the active `deploy` job above the block.
2. Uncomment the block.

The block needs `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN`, which `init` already set, and none of the GCP variables.

Two caveats:

- **It's only a zero-cost stand-in.** The stack runs on the GitHub runner and is thrown away when the job ends, so there is nothing for a tester or user to log in to. The release steps still run.
- **It doesn't remove the need for GCP.** QA deploys only release candidates, and only the cloud acceptance stage (`acceptance-stage.yml`, Cloud Run) creates them. The Docker Compose acceptance gates create none. So you still need the cloud setup for acceptance, and a fully GCP-free pipeline isn't supported today.

## Custom domains (optional, multitier only)

By default, every URL is a Cloud Run URL: `https://<service>-<project-number>.<region>.run.app`. In a multitier repo you can put the acceptance (`stub`), E2E (`real`), QA and production frontends on your own domains. Monolith repos don't support custom domains (`_acceptance-stage.yml` rejects them).

1. **Verify the parent domain.** In [Search Console](https://search.google.com/search-console), verify the parent domain (for example `example.com`) for the Google account `gcloud` uses. Check it with `gcloud domains list-user-verified --project=$(gh variable get GCP_PROJECT_ID)`.
2. **Add the DNS records.** Add a CNAME for each subdomain (for example `bookshop-acc`, `bookshop-e2e`, `bookshop-qa`, and `bookshop` for production) pointing to `ghs.googlehosted.com`.
3. **Deploy once.** Run `gh workflow run acceptance-stage.yml` once, so the frontend services to map exist. For a QA or production domain, also deploy that stage once (`qa-stage.yml`, `prod-stage.yml`).
4. **Map the domains.** Run the script below. It uses `gcloud beta`, which may prompt you to install the beta component.

   ```bash
   ACC_DOMAIN=bookshop-acc.example.com E2E_DOMAIN=bookshop-e2e.example.com gh optivem cloud domains
   QA_DOMAIN=bookshop-qa.example.com PROD_DOMAIN=bookshop.example.com gh optivem cloud domains   # QA and production, once they are deployed
   ```

   It maps `<system>-multitier-<language>-stub-frontend` and `-real-frontend` (and `-qa-frontend` / `-production-frontend` for `QA_DOMAIN` / `PROD_DOMAIN`) to the domains. It sets the repo variables `ACC_DOMAIN`, `E2E_DOMAIN`, `QA_DOMAIN` and `PROD_DOMAIN` only once each mapping is Ready, meaning its certificate has been issued, usually 15–60 minutes after the CNAME resolves. Re-run it with the same variables until each reports ready. Pass only the domains you want: each variable is optional.
   - `gh optivem cloud setup` also calls this script, for the domains `cloud.yaml` names (`environments.<env>.domain`); it ignores these variables. Before the first acceptance run, though, the services don't exist yet, so step 4 is still needed.
5. **Check the caller passes the domains.** `.github/workflows/acceptance-stage.yml` must pass the domains to `_acceptance-stage.yml`, under `with:`:

   ```yaml
   acc-domain: ${{ vars.ACC_DOMAIN }}
   e2e-domain: ${{ vars.E2E_DOMAIN }}
   ```

   Add these lines if they're missing. A multitier scaffold's QA and production callers already pass theirs: `.github/workflows/qa-stage.yml` passes `domain: ${{ vars.QA_DOMAIN }}` to `_qa-stage.yml` and `prod-stage.yml` passes `domain: ${{ vars.PROD_DOMAIN }}` to `_prod-stage.yml`, for every backend language. While a variable is unset the stage stays on `run.app`. From the next run, the UI tests use `https://<domain>`, and the domain is added to the backend's allowed origins and, for a system with sign-in, to the redirect URIs of its Keycloak realms.

`gh optivem cloud teardown` removes the mappings (they go with the GCP project) and the domain variables. Remove the CNAME records yourself.

## 9. Tear it all down

```bash
gh optivem cloud teardown
```

It finds the GCP project through the remote Terraform state, so it works from any clone. Before deleting anything it shows what it will remove and asks you to type the GCP project ID. It then deletes:

1. the GCP project, with all its services, secrets and the kill-switch;
2. the Neon project and all its databases;
3. the repo variables `GCP_PROJECT_ID`, `GCP_REGION`, `GCP_WORKLOAD_IDENTITY_PROVIDER`, `GCP_SERVICE_ACCOUNT`, `SYSTEM_NAME`, `ACC_DOMAIN`, `E2E_DOMAIN`, `QA_DOMAIN`, `PROD_DOMAIN` and `KEYCLOAK_DOMAIN`.

It's safe to re-run: when nothing is left, it prints "Nothing to tear down — already clean." The shared Terraform state project is kept. GHCR packages and the GitHub environments are not touched.

Use `gh optivem cloud teardown`, not a bare `terraform destroy`. A bare destroy removes only the GCP side and leaves the Neon project and the variables behind.

## Add an app secret (your own `terraform/*.local.tf`)

`gh optivem cloud setup` and `cloud teardown` copy every `terraform/*.local.tf` file of your repo into the Terraform run, next to the bundled files, so your own resources are planned, applied and destroyed with the rest. A file that has the name of a bundled Terraform file is refused with a message naming it: rename it. To give the app a secret (for example an email provider's API key):

1. **Declare it** in `terraform/secrets.local.tf`: the secret, and an accessor grant for the runtime service account.

   ```hcl
   resource "google_secret_manager_secret" "app" {
     project   = google_project.this.project_id
     secret_id = "${local.system_name}-email-api-key"
     replication {
       auto {}
     }
     depends_on = [google_project_service.required_apis]
   }

   resource "google_secret_manager_secret_iam_member" "app_accessor" {
     project   = google_project.this.project_id
     secret_id = google_secret_manager_secret.app.secret_id
     role      = "roles/secretmanager.secretAccessor"
     member    = "serviceAccount:${google_service_account.runtime.email}"
   }
   ```

2. **Run** `gh optivem cloud setup`, then **set the value** once, outside git and the Terraform state: `printf '%s' "$VALUE" | gcloud secrets versions add <system>-email-api-key --data-file=- --project <project>`. Add it before the first deploy that reads it: a Cloud Run service whose secret has no version does not start.
3. **Read it in the deploy**: the service's `gcloud run deploy` passes `--set-secrets EMAIL_API_KEY=<system>-email-api-key:latest --service-account runtime@<project>.iam.gserviceaccount.com`, for example in the `local-deploy` action.

`gh optivem cloud teardown` deletes the secret with the project.

## Troubleshooting

**`init` says it skipped QA, QA sign-off, production and cloud acceptance.** `init` (with `--verify-level qa` or `release`) checks for the five variables `setup-gcp.sh` sets. If any is missing, it logs a warning naming them and stops verifying after the Docker acceptance gates. That's expected on a fresh scaffold. Run `gh optivem cloud setup`, then dispatch the stages yourself (steps 4–5). Missing variables in a workflow run mean the same thing: setup hasn't run, or teardown removed them.

**`Cloud Run service name '<name>' is N characters (max 49). Use a shorter SYSTEM_NAME`.** Your system name is too long for your flavor (see [step 2](#2-choose-the-system-name)). Run `gh optivem cloud teardown`, set a shorter `system` in `cloud.yaml`, run `gh optivem cloud setup`, and re-run the stages from cloud acceptance.

**Changing `SYSTEM_NAME` after the first deploy.** Don't change it in place. The Keycloak realms are imported once, with redirect URIs built from the service names, and an imported realm is never updated. So a new name needs a fresh Keycloak database as well as new services. The clean way is `gh optivem cloud teardown`, then the new `system` in `cloud.yaml` and `gh optivem cloud setup`, which creates a new GCP project and a new Neon project, and with it a new Keycloak database. Run teardown *first*: the Neon project is found by name, so after a rename the old one would be left behind.

**Workflows fail to authenticate to GCP after you renamed or transferred the repo.** Workload Identity Federation only trusts the exact `<owner>/<repo>` the setup ran for. The Terraform state is also stored under that `<owner>/<repo>` prefix, so running `gh optivem cloud setup` after a rename would find no state and create a *second* project. Safest order:

1. Rename the repo back, or run teardown before you rename.
2. Run `gh optivem cloud teardown`.
3. Rename or transfer the repo.
4. Run `gh optivem cloud setup` again.
5. Make the new GHCR packages public and run the stages again.

*(Unverified alternative: copy the state objects in `gs://<state-project>-tfstate/<old-owner>/<old-repo>/` to the new prefix, then set `system` in `cloud.yaml` to the old name and re-run `gh optivem cloud setup`. Terraform should then update the WIF binding in place.)*

**`No active billing account found`.** Set one up at <https://console.cloud.google.com/billing> and re-run.

**Cloud stages fail after working before, and Cloud Run returns errors about billing.** The kill-switch probably fired. See [Cost](#7-cost-and-the-billing-kill-switch).

**`Not authenticated to Neon` / `several organizations`.** Run `npx -y neonctl login` or export `NEON_API_KEY`, then set `NEON_ORG_ID` as the script tells you.

**`gcloud` asks you to log in again every day.** That's a Google Workspace session policy. The fix is in the Troubleshooting section of the bundled [`terraform/README.md`](../internal/scaffolding/cloudsetup/bundle/terraform/README.md#troubleshooting).

## Reference

- The bundled [`terraform/README.md`](../internal/scaffolding/cloudsetup/bundle/terraform/README.md) covers `cloud.yaml`, naming, variables, remote state, the full cost model, the kill-switch and troubleshooting.
- optivem/shop, a larger system with the same stages, documents [environments](https://github.com/optivem/shop/blob/main/docs/environments.md), the [acceptance stage](https://github.com/optivem/shop/blob/main/docs/pipeline/acceptance-stage.md), and the [QA and production stages](https://github.com/optivem/shop/blob/main/docs/pipeline/qa-and-prod-stages.md).
