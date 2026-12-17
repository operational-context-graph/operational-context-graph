# postgresql

This subchart owns the CloudNativePG (CNPG) `Cluster` for the relational store. It also declares the service roles and their grants.

The CNPG operator MUST be installed first, in version 1.31.0 or later. Older versions have no `permissions` field in the `Database` resource. The grants are then missing, and every migration fails with `permission denied for schema public`. The operator creates roles and grants from Kubernetes resources.

## What the chart creates

| Resource | Purpose |
| --- | --- |
| `Cluster` | Runs PostgreSQL. The `initdb` bootstrap creates the database and its owner. |
| `Cluster.spec.managed.roles` | Creates one login role per service and keeps its password in sync. |
| `Database` | Grants the roles access to the database. |

CNPG exposes the primary at `<release>-postgresql-rw`. The service charts default to this host.

## Provisioning flow

1. The `Cluster` starts. The bootstrap creates database `database.name`, owned by `database.user`. The owner password comes from `database.userSecret`.
2. CNPG creates each role in `roles`. It sets the password from the role Secret.
3. The `Database` resource grants each role `CONNECT` on the database and `CREATE` on the `public` schema.
4. Each service runs its migrations as its own role. The role owns the tables it creates.

PostgreSQL 15 and later does not give ordinary roles `CREATE` on `public`. The grant in step 3 is required.

The services have separate tables and separate migration version tables. One service cannot read the other's tables.

## Secrets

You MUST create these Secrets before the install. The chart never stores passwords.

| Secret | Keys | Read by |
| --- | --- | --- |
| `database.userSecret` (default `postgres-secret`) | `username`, `password` | CNPG, for the database owner |
| Each `roles[].passwordSecret` | `username`, `password` | CNPG, and the matching service |

Each Secret MUST have type `kubernetes.io/basic-auth` with both keys. The `username` SHOULD equal the role name. The tested setup does.

Each role Secret MUST carry the label `cnpg.io/reload=true`. Without it, CNPG ignores password changes.

```sh
kubectl create secret generic postgres-inventory-secret \
  --type=kubernetes.io/basic-auth \
  --from-literal=username=ocg_inventory \
  --from-literal=password=<password> \
  -n <namespace>
kubectl label secret postgres-inventory-secret cnpg.io/reload=true -n <namespace>
```

The service reads the same Secret through its own `database.passwordSecret`. This keeps one source for each password.

## Values

| Value | Default | Meaning |
| --- | --- | --- |
| `database.name` | `""` | Database to bootstrap. Empty uses `global.postgresql.database`, then `ocg`. |
| `database.user` | `ocg` | Database owner. No service uses it. |
| `database.userSecret` | `postgres-secret` | Secret for the owner. |
| `roles` | `[]` | List of `name` and `passwordSecret`. Empty uses `global.postgresql.users`. |
| `instances` | `1` | PostgreSQL instances. Use 3 or more for high availability. |

If `roles` and `global.postgresql.users` are both empty, the chart creates no managed roles and no `Database` resource.

## Rerun and rotation

There is nothing to rerun. CNPG keeps the roles and grants in the declared state.

To rotate a password:

1. Update the role Secret.
2. Wait for CNPG to apply it. This takes about 20 seconds.
3. Restart the service pods, because they read the password at start.

```sh
kubectl rollout restart deployment -n <namespace> <release>-inventory-store <release>-data-ingestion
```

## Ordering

The grants arrive a few seconds after the pods start. A service can fail once with `permission denied for database`. Its init container then retries and succeeds. This needs no action.

## Limits

- The bootstrap runs once. Changing `database.name` or `database.user` on an existing cluster does not rename anything.
- The owner `ocg` still owns data from earlier installs. The new roles cannot read it. Move each table with `ALTER TABLE <table> OWNER TO <role>`.
- Connections use TLS with `sslmode=require`. This encrypts but does not verify the server. The production target is `verify-full`.

## Troubleshooting

```sh
kubectl get cluster,database -n <namespace>
kubectl get cluster <release>-postgresql -n <namespace> \
  -o jsonpath='{.status.managedRolesStatus}'
```

| Symptom | Likely cause |
| --- | --- |
| Role is not listed under `reconciled` | The role Secret is missing or has the wrong type. |
| `Database` shows `APPLIED false` | A role in `roles` does not exist yet. CNPG retries. |
| New password rejected after a rotation | The Secret lacks the `cnpg.io/reload=true` label. |
| `permission denied for schema public` that persists | The `Database` resource is not applied. Check its status. |
