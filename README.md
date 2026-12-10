# sequencer
Simple Golang tasker with graphical UI

## 1. What it is and what it needs

There are two programs:

- `cmd/sequencer`: a CLI that runs a YAML pipeline of shell tasks and manages decisions, specs and epics on the web app.
- `cmd/sequencer-web`: the web dashboard. This is what gets deployed.

The web app needs PostgreSQL. The schema is created by
[goose](https://github.com/pressly/goose) migrations in `migrations/`. The app
never migrates the schema itself.

| Setting | Purpose |
|---|---|
| `DATABASE_URL` | Postgres URL, e.g. `postgres://user:pass@host:5432/sequencer?sslmode=require`. API keys are stored there, so without it no key can be created or used |
| `PORT` | HTTP port (default `8080`) |
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | GitHub OAuth app used for login |
| `APP_BASE_URL` | Public URL of the app (default `http://localhost:8080`); the OAuth callback is `APP_BASE_URL/callback` |
| `SESSION_KEY` | Key for the session cookie (random if unset, so logins don't survive a restart) |
| `GITHUB_AUTH` | `false` turns login off. Only for local testing, never in a deployment |

The app starts even when the database is down or `DATABASE_URL` is unset. Two
endpoints report its state:

- `GET /livez`: always `200 {"status":"up"}`.
- `GET /readyz`: `200 {"status":"up","database":"up"}` when the database
  responds, otherwise `503` with `"database":"down"` (or `"not configured"`
  when `DATABASE_URL` is unset).

## 2. Run it locally

You need Docker with Compose v2.

```sh
make dev-up
```

This starts Postgres, applies the migrations, and builds and starts the app
from the deployment Dockerfile. Open http://localhost:8080. Login is off, so
every page is open. Press Ctrl+C to stop, and run `make dev-down` to remove the
containers (the data is kept).

## 3. Develop locally

Run Postgres in Docker and the app with `go run`:

```sh
make db-up            # Postgres on localhost:5432 (user, password and db: sequencer)
make db-migrate-up    # create or update the schema

export DATABASE_URL='postgres://sequencer:sequencer@localhost:5432/sequencer?sslmode=disable'
GITHUB_AUTH=false go run ./cmd/sequencer-web    # http://localhost:8080
```

After editing the code, stop `go run` (Ctrl+C) and start it again. To change
the schema:

```sh
make db-migrate-create MIGRATION=add_something   # creates migrations/0000N_add_something.sql
# write the -- +goose Up / -- +goose Down SQL in it
make db-migrate-up
```

For development and tests, `make db-seed` loads the SQL in `seed/` (a GitHub
user and a few projects) after the migrations. It is not a migration and is
never deployed, and running it again changes nothing.

`make db-down` stops Postgres and keeps the data; `docker compose down -v`
wipes it. This setup shares the container and data with `make dev-up`, but both
serve on port 8080, so run one at a time (or set `PORT`).

| Target | What it does |
|---|---|
| `make build` | Builds `dist/sequencer` and `dist/sequencer-web` |
| `make test` | Runs all the Go tests |
| `make lint` | Runs golangci-lint, with `--fix` |
| `make coverage` | Short coverage summary (`test-coverage` and `coverage-html` give full reports) |
| `make clean` | Removes `dist/` and the coverage files |
| `make dev-up` / `dev-down` | Whole app in Docker on :8080 / remove its containers |
| `make db-up` / `db-down` | Only Postgres in Docker on :5432 / stop it (data is kept) |
| `make db-migrate-up` | Applies every pending migration |
| `make db-migrate-down` | Rolls back the latest migration |
| `make db-migrate-status` | Lists the migrations and which ones are applied |
| `make db-migrate-create MIGRATION=name` | Creates the next numbered, empty migration file |
| `make db-seed` | Loads the development data in `seed/` (not for production) |

## 4. Use the CLI

```sh
go run ./cmd/sequencer task run examples/simple-hello-world/pipeline.yaml
```

Projects group everything else: every decision, spec and epic belongs to one
project. Decisions, specs and epics are markdown documents stored by the web
app. Everyone can list and read projects and documents. Creating one needs an
API key (from the API keys page), and only its creator can change or delete it.
Deleting a project only marks it inactive: it disappears from the UI and the
API, and its documents are kept.

```sh
export SEQUENCER_URL=http://localhost:8080   # the default; --server overrides it
export SEQUENCER_API_KEY=seq_...             # --api-key overrides it

sequencer project create payments --description "Card payments" --repo https://github.com/acme/payments --website https://pay.example.com
sequencer project update payments --name billing   # only the flags given change
sequencer project list
sequencer project get billing
sequencer project delete billing

export SEQUENCER_PROJECT=payments            # --project overrides it
sequencer decision create --title "Use Postgres" -f adr-001.md
echo "# Use Go" | sequencer decision create --project payments --title "Use Go"   # without -f, reads stdin
sequencer decision list                      # --project filters
sequencer decision get 1
sequencer decision delete 1
```

`sequencer spec ...` and `sequencer epic ...` take the same commands and flags.

## 5. Deploy to Azure Web Apps (first setup)

The database is an Azure Database for PostgreSQL **Flexible Server** with
private access only: it lives in a VNet and has no public endpoint. Replace the
`<...>` values.

1. **Create the server and the database in the VNet.**

   ```sh
   az postgres flexible-server create \
     --resource-group <rg> --name <server> --location <region> \
     --admin-user <admin> --admin-password '<password>' \
     --tier Burstable --sku-name Standard_B1ms --version 17 \
     --vnet <vnet> --subnet <db-subnet>
   az postgres flexible-server db create \
     --resource-group <rg> --server-name <server> --database-name sequencer
   ```

   Inside the VNet, `<server>.postgres.database.azure.com` resolves to the
   server's private IP through the private DNS zone that Azure links to the
   VNet.

2. **Connect the web app to the VNet** (use a separate subnet for it):

   ```sh
   az webapp vnet-integration add --resource-group <rg> --name <app> \
     --vnet <vnet> --subnet <app-subnet>
   ```

3. **Run the migrations** from inside the VNet. See
   [6. Database migrations](#6-database-migrations).

4. **Configure the app** with App Settings:

   ```sh
   az webapp config appsettings set --resource-group <rg> --name <app> --settings \
     DATABASE_URL='postgres://<admin>:<password>@<server>.postgres.database.azure.com:5432/sequencer?sslmode=require' \
     GITHUB_CLIENT_ID=<id> GITHUB_CLIENT_SECRET=<secret> \
     APP_BASE_URL=https://<app>.azurewebsites.net SESSION_KEY=<random-key>
   ```

   URL-encode the password if it contains characters such as `@`, `:` or `/`,
   and keep `sslmode=require` (Azure enforces TLS). Do not use the
   *Connection strings* section: it passes the value in ADO.NET format, which
   the app cannot parse.

5. **Set the health check** (*Monitoring → Health check*) to `/livez`. Not
   `/readyz`: App Service replaces unhealthy instances, so a database outage
   would recycle all of them. After deploying, check the database connection:

   ```sh
   curl https://<app>.azurewebsites.net/readyz
   ```

6. **Troubleshooting.**
   - `"database":"not configured"`: the `DATABASE_URL` App Setting is missing.
   - `"database":"down"`: the app's log stream shows the error. Check the VNet
     integration, the credentials, the database name and `sslmode=require`.
   - A migration that times out is not running inside the VNet.

## 6. Database migrations

The `db-migrate-*` targets run goose v3.30.2 with `go run`, which needs Go 1.26
(with the default `GOTOOLCHAIN=auto`, Go downloads it). They use the local
database unless you pass `DATABASE_URL`. Keep the goose version in sync with
the image in `compose.yaml`.

The Azure database has no public endpoint, so its migrations must run from
inside the VNet. Use Cloud Shell for manual runs, or a Container Apps job for
runs from CI.

In the examples below, `DATABASE_URL` is:

```sh
export DATABASE_URL='postgres://<admin>:<password>@<server>.postgres.database.azure.com:5432/sequencer?sslmode=require'
```

### Manual: Azure Cloud Shell in the VNet

One-time setup (Microsoft publishes templates for it under "Deploy Cloud Shell
into an Azure virtual network"):

- a subnet in the database's VNet, delegated to
  `Microsoft.ContainerInstance/containerGroups`
- an Azure Relay namespace with a private endpoint in the VNet
- a storage account for the Cloud Shell file share

Then open Cloud Shell, choose the VNet option and that subnet, and run:

```sh
git clone <repo-url> && cd sequencer
make db-migrate-status DATABASE_URL="$DATABASE_URL"
make db-migrate-up DATABASE_URL="$DATABASE_URL"
```

If fetching Go 1.26 is a problem, use the goose binary instead:

```sh
curl -fsSL -o goose https://github.com/pressly/goose/releases/download/v3.30.2/goose_linux_x86_64
chmod +x goose
./goose -dir migrations postgres "$DATABASE_URL" up
```

### Automatic: a Container Apps job in the VNet

The job runs goose inside the VNet. Whoever starts it (for example a
GitHub-hosted CI runner) only talks to the Azure API.

**Build the image.** The official goose image does not contain the
migrations, so build one that adds them. Do this before creating the job, and
again for every release:

```sh
az acr login --name <acr>
docker build -t <acr>.azurecr.io/sequencer-migrations:<tag> -f - . <<'EOF'
FROM ghcr.io/pressly/goose:v3.30.2
COPY migrations /migrations
EOF
docker push <acr>.azurecr.io/sequencer-migrations:<tag>
```

**Once:** create a Container Apps environment in a dedicated subnet of the VNet
(see the Azure docs for its size and delegation) and the job:

```sh
az containerapp env create --resource-group <rg> --name <env> --location <region> \
  --infrastructure-subnet-resource-id <subnet-id> --internal-only true

az containerapp job create --resource-group <rg> --name sequencer-migrate --environment <env> \
  --trigger-type Manual --replica-timeout 600 --replica-retry-limit 0 \
  --image <acr>.azurecr.io/sequencer-migrations:<tag> \
  --registry-server <acr>.azurecr.io --registry-identity system \
  --secrets db-url="$DATABASE_URL" \
  --env-vars GOOSE_DRIVER=postgres GOOSE_DBSTRING=secretref:db-url GOOSE_MIGRATION_DIR=/migrations \
  --args up
```

The job pulls the image with its system-assigned identity, which needs the
`AcrPull` role on the registry. If the first run fails to pull, run
`az role assignment create --role AcrPull --assignee <job-principal-id> --scope <acr-id>`.

**Every release:** build and push a new image as above, point the job at it
and start it:

```sh
az containerapp job update --resource-group <rg> --name sequencer-migrate \
  --image <acr>.azurecr.io/sequencer-migrations:<tag>
az containerapp job start --resource-group <rg> --name sequencer-migrate
az containerapp job execution list --resource-group <rg> --name sequencer-migrate -o table
```

In CI, run these before deploying the app, and fail the pipeline if the
execution does not end in `Succeeded`. The goose output is in the environment's
Log Analytics workspace.
