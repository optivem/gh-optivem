# Onboard a new external system

A story that uses an external system the repo does not know yet (an email provider, a payment gateway) stops at `validate-external-systems-registered`:

```
validate-external-systems-registered: ... external system(s) email not registered in gh-optivem.yaml external-systems: ...
```

This page is the route from nothing to a story that passes that check and runs in the pipeline. The examples onboard an email provider called `email` that needs an API key, in a repo laid out like greeter (one `gh-optivem-<variant>.yaml` per architecture and language, WireMock stubs in `external-systems/stubs`). Replace `email` / `EMAIL` with your system's name.

The steps, in order:

1. [Pick the name](#1-pick-the-name)
2. [Register it in `external-systems:`](#2-register-it-in-external-systems)
3. [Add the driver where the registration check looks](#3-add-the-driver)
4. [Add the stub and wire it in Docker Compose](#4-add-the-stub-to-docker-compose)
5. [Point the system tests at it](#5-point-the-system-tests-at-it)
6. [Give the cloud stages its URL and secret](#6-the-cloud-stages-url-and-secret)
7. [Check it](#7-check-it)

## 1. Pick the name

One lowercase name, used everywhere: the `external-systems:` key, the driver folder name, the stub's URL prefix and the environment variable prefix (`EMAIL_API_URL`). The registration check compares the key with the **first folder under the external driver port** (`system-test.paths.external-system-driver-port`) case-insensitively, and so with the `External System: <name>` lines of a ticket's External System Contract Criteria. A driver folder named `Email` (the .NET and TypeScript convention) matches the key `email`.

## 2. Register it in `external-systems:`

One command makes the edits of this step and of step 4 (all but the system code) in every config and compose file. Run it in the repo root:

```bash
gh optivem external-system add email --real-url https://sandbox.email-provider.example/v1
```

`--real-url` is the provider's sandbox. Add `--no-api-key` for a provider that needs no key. The command copies the shape of the external systems already in the repo, keeps comments and layout, and adds nothing twice when you run it again. If a file can't be edited, it names the file and changes nothing. It registers `real-kind: test-instance`; for a `simulator`, or for the repo's first external system, make the edits by hand as described here and in step 4.

By hand, add the entry to **every** `gh-optivem-*.yaml` of the repo (each config is complete on its own, legacy variants included):

```yaml
external-systems:
    email:
        real-kind: test-instance   # the provider's sandbox honours the contract
        stub:
            path: external-systems/stubs
            repo: <owner>/<repo>
```

- `real-kind: test-instance`: the contract-real tests run against the provider's own sandbox; there is nothing to build on the real side. This is the usual choice for a SaaS provider with a test mode or a sandbox key.
- `real-kind: simulator`: you build a stand-in for the real system; add a `simulator:` block (`path`, `repo`) next to `stub:`. Use it only when the provider has no sandbox.
- `stub:` is always present: the WireMock folder the acceptance and contract-stub tests run against. A repo with one WireMock container for every system uses the same `path` for all of them.

Check the entry with `gh optivem config validate --all-configs`.

## 3. Add the driver

The registration check finds the systems a story touches from the files it changes under `system-test.paths.external-system-driver-port`: the first folder under that path is the system's name. Put the new system's port there, and its adapters (one for the real system, one for the stub) under `system-test.paths.external-system-driver-adapter`, in the same shape as the existing external system. In greeter's Java tests:

```
system-test/java/src/main/java/com/mycompany/mygreeter/testkit/driver/port/external/email/      # EmailDriver, its request/response DTOs
system-test/java/src/main/java/com/mycompany/mygreeter/testkit/driver/adapter/external/email/   # EmailRealDriver, EmailStubDriver, their clients
```

The ATDD flow writes these files itself for a story whose External System Contract Criteria name the system; you only need the folder name to match the key. Write them by hand when you onboard without a story.

## 4. Add the stub to Docker Compose

`gh optivem external-system add` (step 2) has already made edits 1 to 4 below. Add the other mappings your tests need, then do edit 5 yourself.

1. **Stub mappings**: add WireMock mappings under the stub path, every URL under the system's prefix, and a health mapping the runner probes:

   ```
   external-systems/stubs/mappings/email-health.json   # GET /email/health -> 200
   ```

   ```json
   { "request": { "method": "GET", "url": "/email/health" }, "response": { "status": 200 } }
   ```

2. **Stub compose files** (`docker-compose.local.stub.yml`, `docker-compose.pipeline.stub.yml` of each language and architecture): the existing `external-system-stubs` WireMock service already serves every mapping, so give only the system under test the stub's URL, next to the existing one:

   ```yaml
       environment:
         - EMAIL_API_URL=http://external-system-stubs:8080/email
         - EMAIL_API_KEY=stub-key
   ```

3. **Real compose files** (`docker-compose.local.real.yml`, `docker-compose.pipeline.real.yml`): the provider's sandbox URL, and the key from the environment, never a literal:

   ```yaml
       environment:
         - EMAIL_API_URL=https://sandbox.email-provider.example/v1
         - EMAIL_API_KEY=${EMAIL_API_KEY:?set EMAIL_API_KEY to the sandbox key}
   ```

4. **`systems.yaml`**: add the stub's health probe to the `stub` system's `externalSystems:`, so `gh optivem system start` waits for it:

   ```yaml
       externalSystems:
         - name: Email API (Stub)
           url: http://localhost:9112/email/health
           containerName: external-system-stubs
   ```

5. **The system code** reads `EMAIL_API_URL` and `EMAIL_API_KEY` from its environment (its config file maps them, like the existing system's URL).

Check each changed compose file with `docker compose -f <file> config`: it fails on a YAML or interpolation error (`EMAIL_API_KEY` must be set in your shell for the real files).

## 5. Point the system tests at it

The tests reach the stub (to set it up and to verify calls) and, in the contract-real suite, the sandbox. Each language's test configuration reads one base URL per mode, like the existing system: `EMAIL_API_BASE_URL_STUB` and `EMAIL_API_BASE_URL_REAL` (greeter's Java `ConfigurationLoader`, the .NET and TypeScript configuration next to it), defaulting to the local stub (`http://localhost:9112/email`) and the sandbox URL. The defaults live in the test configuration files, one entry per file (greeter's Java: `test-config-{local,acceptance}-{stub,real}.yml` under `src/main/resources`, key `test.email.api.baseUrl`); the loader reads the entry and the `Configuration` class carries it to the driver. The contract-real tests read the sandbox key from `EMAIL_API_KEY`; locally, put it in your shell or the user-level `.env`, never in the repo.

## 6. The cloud stages: URL and secret

The pipeline deploys the system to Cloud Run twice: the acceptance stage (against the stub and against the real system) and the deploy stages (QA, production; always real).

1. **The secret**: declare it in `terraform/secrets.local.tf`, run `gh optivem cloud setup`, and set its value once, as in [Add an app secret](cloud-setup.md#add-an-app-secret-your-own-terraformlocaltf). The secret is named `<system>-email-api-key`.
2. **`_deploy-stage.yml`**: in each `gcloud run deploy` of the system (monolith `Deploy System`, multitier `Deploy Backend`), add the real URL to the env file next to the existing system's URL, and the key as a secret:

   ```bash
   '{ ..., JSONPLACEHOLDER_API_URL:"https://jsonplaceholder.typicode.com",
          EMAIL_API_URL:"https://api.email-provider.example/v1", ... }'
   gcloud run deploy "$SYSTEM_SERVICE" ... \
     --set-secrets "EMAIL_API_KEY=${SYSTEM}-email-api-key:latest"
   ```

3. **`_acceptance-stage.yml`**: where the stack's URLs are written (`if [[ "$STACK" == stub ]]`), add the system's URL for both stacks, then pass it into the deployed system's env file like the existing one, and the key the same way as in the deploy stage:

   ```bash
   if [[ "$STACK" == stub ]]; then
     echo "EMAIL_API_URL=$(url "${p}-${EXT_SERVICE}")/email"
   else
     echo "EMAIL_API_URL=https://sandbox.email-provider.example/v1"
   fi
   ```

   and where the test URLs per mode are written, `EMAIL_API_BASE_URL_${mode}`. Add the stub's health URL to the stub stack's `externalSystems` list next to the existing one. The stub stack needs no real key: give it `EMAIL_API_KEY=stub-key` in the env file.

4. **The test runner**: the contract-real suite needs the sandbox key. Add a repository secret (`gh secret set EMAIL_API_KEY`) and pass it to the step that runs the system tests (`env: EMAIL_API_KEY: ${{ secrets.EMAIL_API_KEY }}`).

## 7. Check it

- `gh optivem config validate --all-configs` passes.
- `docker compose -f <file> config` passes for every compose file you changed.
- The system tests compile (`gh optivem compile`).
- `gh optivem system start` (stub) brings the stub up healthy, and `gh optivem system-test run --suite contract-stub` runs.
- `gh optivem config check-external-system email --all-configs` passes: the same check as `validate-external-systems-registered`, run without a story. It exits non-zero and names what is missing. In a repo with one `gh-optivem.yaml`, leave out `--all-configs`.
- A story whose External System Contract Criteria name `External System: email` then passes `validate-external-systems-registered` too.
