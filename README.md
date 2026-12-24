### Local Docker

```bash
cp .env.example .env   # set JWT_SECRET (required); Postgres vars optional
docker compose up --build
curl -sS http://127.0.0.1:8080/health
```

One-off without Compose:

```bash
docker build -t orion2.0:local .
docker run --rm -p 8080:8080 --env-file .env \
  --read-only --cap-drop=ALL --security-opt=no-new-privileges \
  orion2.0:local
```

### Database Migrations (Manual — Production)

Before deploying to production, apply the following idempotent SQL scripts against the production Postgres database (run `CONCURRENTLY` index scripts outside a transaction block):

- `scripts/add_users_role.sql` — adds the `role` column/constraint to `users`
- `scripts/create_dashboard_indexes.sql` — adds partial/covering indexes on `plymkt_markets` and `trades` for `/api/dashboard/*`
- `scripts/create_tags_indexes.sql` — adds the trending-score index on `tags` for `/api/top-nav`

### TODO

- [ ] Run `scripts/add_users_role.sql`, `scripts/create_dashboard_indexes.sql`, and `scripts/create_tags_indexes.sql` on the production database.
- [ ] Automate SQL migrations (e.g., use a lightweight tool like `goose` with `-- +goose NO TRANSACTION` for `CONCURRENTLY` indexes, triggered by a single GitHub Actions step on push to `main` using a `DATABASE_URL` secret — zero Vercel compute overhead and no Jenkins/Ansible needed).
- [ ] Convert `internal/dashboard/Service` from lazy snapshot + manual `POST /api/dashboard/refresh` into an interval-based background refresh service once off free-tier compute limits.
