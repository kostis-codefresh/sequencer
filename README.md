# sequencer
Simple Golang tasker with graphical  UI

## PostgreSQL

The web app (`cmd/sequencer-web`) reads its database from `DATABASE_URL`, a
`postgres://` URL. It starts even when the database is down or `DATABASE_URL`
is unset:

- `GET /livez`: liveness. It always answers `200 {"status":"up"}`.
- `GET /readyz`: readiness. It answers `200 {"status":"up","database":"up"}` when
  the database responds. Otherwise it answers `503` with `"database":"down"`, or
  `"database":"not configured"` when `DATABASE_URL` is unset.

Migrations live in `migrations/` and run with [goose](https://github.com/pressly/goose).
The app never migrates the schema itself.

### Local development

Both workflows need Docker with Compose v2. Both use the same Postgres
container and data volume, so you can switch between them.

#### Workflow 1: just run the app

To see the app running without touching the code:

```sh
make dev-up
```

This starts Postgres, applies the migrations, then builds and starts the app
from the same Dockerfile used for deployment. Open http://localhost:8080 once
the logs settle. GitHub login is off (`GITHUB_AUTH=false`), so every page is
open. Press Ctrl+C to stop it, and run `make dev-down` to remove the containers.

#### Workflow 2: run Postgres in Docker, run and change the app with `go run`

```sh
make db-up            # Postgres on localhost:5432 (user, password and db: sequencer)
make db-migrate-up    # create or update the schema

export DATABASE_URL='postgres://sequencer:sequencer@localhost:5432/sequencer?sslmode=disable'
GITHUB_AUTH=false go run ./cmd/sequencer-web    # http://localhost:8080
```

Edit the code, then stop `go run` (Ctrl+C) and start it again. To change the
schema, add a migration and apply it:

```sh
make db-migrate-create MIGRATION=add_something   # creates migrations/0000N_add_something.sql
# write the -- +goose Up / -- +goose Down SQL in it
make db-migrate-up
```

When you are done, run `make db-down`. The data is kept for the next
`make db-up`; `docker compose down -v` wipes it.

`make dev-up` and `go run` both serve on port 8080, so run only one at a time
(or set `PORT` for `go run`).

### Makefile targets

| Target | What it does |
|---|---|
| `make build` | Builds `dist/sequencer` and `dist/sequencer-web` |
| `make test` | Runs all the Go tests |
| `make lint` | Runs golangci-lint, with `--fix` |
| `make coverage` | Prints a short coverage summary (`test-coverage` and `coverage-html` give full reports) |
| `make clean` | Removes `dist/` and the coverage files |
| `make dev-up` | Workflow 1: Postgres + migrations + app in Docker, on :8080 |
| `make dev-down` | Stops and removes the containers from `make dev-up` (the data is kept) |
| `make db-up` | Starts only Postgres in Docker on :5432 and waits until it is ready |
| `make db-down` | Stops Postgres (and the app container, if running); the data is kept |
| `make db-migrate-up` | Applies every pending migration |
| `make db-migrate-down` | Rolls back the latest migration |
| `make db-migrate-status` | Lists the migrations and which ones are applied |
| `make db-migrate-create MIGRATION=name` | Creates the next numbered, empty migration file in `migrations/` |

The `db-migrate-*` targets use the local database by default. To run them
against another one, pass `DATABASE_URL`, for example
`make db-migrate-up DATABASE_URL='postgres://...?sslmode=require'`. They run
goose v3.30.2 with `go run`, which needs Go 1.26 (with the default
`GOTOOLCHAIN=auto`, Go downloads it).

### Deploying to Azure Web Apps

The app needs an Azure Database for PostgreSQL **Flexible Server**. The examples
use the Azure CLI. Replace the `<...>` values.

1. **Create the server and the database.**

   ```sh
   az postgres flexible-server create \
     --resource-group <rg> --name <server> --location <region> \
     --admin-user <admin> --admin-password '<password>' \
     --tier Burstable --sku-name Standard_B1ms --version 17 \
     --public-access None
   az postgres flexible-server db create \
     --resource-group <rg> --server-name <server> --database-name sequencer
   ```

2. **Open the network.** Choose one option:
   - **Public access.** Let Azure services in (this also covers the web app),
     and add your own IP so that you can run the migrations from your machine:

     ```sh
     az postgres flexible-server firewall-rule create --resource-group <rg> --name <server> \
       --rule-name allow-azure --start-ip-address 0.0.0.0 --end-ip-address 0.0.0.0
     az postgres flexible-server firewall-rule create --resource-group <rg> --name <server> \
       --rule-name my-ip --start-ip-address <your-ip> --end-ip-address <your-ip>
     ```

     The `0.0.0.0` rule admits every Azure service, including other
     customers'. For production, choose private access instead.
   - **Private access.** Create the server with `--vnet`/`--subnet` instead of
     `--public-access`, and enable VNet integration on the web app in the same
     VNet. The migrations then have to run from inside that VNet, for example
     from a jump box or a CI runner there.

3. **Run the migrations.** The password must be URL-encoded when it contains
   characters such as `@`, `:` or `/`. Azure enforces TLS, so keep
   `sslmode=require`.

   ```sh
   make db-migrate-up DATABASE_URL='postgres://<admin>:<password>@<server>.postgres.database.azure.com:5432/sequencer?sslmode=require'
   ```

   Then run `make db-migrate-status` with the same `DATABASE_URL` to check
   which migrations were applied.

4. **Point the web app at the database.** Set `DATABASE_URL` as an
   **App Setting**:

   ```sh
   az webapp config appsettings set --resource-group <rg> --name <app> \
     --settings DATABASE_URL='postgres://<admin>:<password>@<server>.postgres.database.azure.com:5432/sequencer?sslmode=require'
   ```

   Do not use the web app's *Connection strings* section. It hands the value
   to the app in ADO.NET format (`Server=...;Database=...`), which the app
   cannot parse.

5. **Set the health check.** Under *Monitoring → Health check*, set the path
   to `/livez`. App Service pulls instances that fail the health check out
   of rotation and replaces them, so pointing it at `/readyz` would recycle
   every instance during a database outage. After a deployment, check the
   database connection with:

   ```sh
   curl https://<app>.azurewebsites.net/readyz
   ```

6. **Troubleshooting.**
   - `"database":"not configured"`: the `DATABASE_URL` App Setting is missing.
   - `"database":"down"`: the app's log stream shows the actual error. Check
     the firewall or VNet, the credentials, the database name, and
     `sslmode=require`.
   - A migration that times out from your machine usually means your IP is
     not in the firewall rules.
