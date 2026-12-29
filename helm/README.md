# Operational Context Graph (OCG) Helm Chart

Umbrella chart that deploys the full Operational Context Graph stack into a Kubernetes namespace.

## Cluster setup (once per cluster)

### 1. Install the Doris Operator

The Doris Operator is a cluster-scoped controller with its own lifecycle. It is not bundled in this chart. Install it once per cluster before deploying OCG:

```sh
helm repo add doris https://charts.selectdb.com
helm repo update
helm install doris-operator doris/doris-operator \
  --version 25.8.0 \
  --namespace doris-operator \
  --create-namespace
```

If you previously installed the operator as a standalone release into the OCG namespace, transfer ownership annotations before upgrading to avoid conflicts:

```sh
for resource in \
  "serviceaccount/doris-operator" \
  "role/leader-election-role" \
  "rolebinding/leader-election-rolebinding" \
  "deployment/doris-operator" \
  "service/doris-service" \
  "secret/doris-operator-secret-cert"; do
  kubectl annotate $resource -n <namespace> \
    meta.helm.sh/release-name=ocg --overwrite
done
kubectl annotate clusterrole/doris-operator \
  meta.helm.sh/release-name=ocg --overwrite
kubectl annotate clusterrolebinding/doris-operator-rolebinding \
  meta.helm.sh/release-name=ocg --overwrite
```

### 2. Install the CloudNativePG operator

The CloudNativePG (CNPG) operator creates the PostgreSQL cluster, the roles and the databases. Install it once per cluster, in version 1.25.0 or later. The chart was tested with 1.31.0. Older versions have no `Database` resource.

```sh
helm repo add cnpg https://cloudnative-pg.github.io/charts
helm upgrade --install cnpg cnpg/cloudnative-pg \
  --version 0.30.0 \
  --namespace cnpg-system \
  --create-namespace
```

Chart version 0.30.0 installs operator 1.31.0.

## Namespace setup (per environment)

### 1. Create secrets

```sh
# PostgreSQL database owner. CloudNativePG reads username and password.
kubectl create secret generic postgres-secret \
  --type=kubernetes.io/basic-auth \
  --from-literal=username=ocg \
  --from-literal=password=<owner-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -

# One PostgreSQL role per service. The username MUST equal the role name.
# The label makes CloudNativePG apply later password changes.
for pair in inventory:ocg_inventory ingestion:ocg_ingestion; do
  kubectl create secret generic "postgres-${pair%%:*}-secret" \
    --type=kubernetes.io/basic-auth \
    --from-literal=username="${pair##*:}" \
    --from-literal=password=<password-for-${pair##*:}> \
    -n <namespace> --dry-run=client -o yaml | kubectl apply -f -
  kubectl label secret "postgres-${pair%%:*}-secret" cnpg.io/reload=true \
    -n <namespace> --overwrite
done

# Doris root password. Use a long random value. You also pass its two-stage SHA-1
# hash at install time (see the next step), and the two MUST match.
kubectl create secret generic doris-admin-secret \
  --type=kubernetes.io/basic-auth \
  --from-literal=username=root \
  --from-literal=password=<doris-root-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -

# Password of the Doris user ocg_telemetry. The provisioning Job creates the user,
# and telemetry-store reads the same Secret to build its connection strings.
# Use only A-Z a-z 0-9 . _ ~ ! * ( ) + , ; : = & and - in the password.
# The Job rejects other characters.
kubectl create secret generic doris-telemetry-secret \
  --from-literal=password=<doris-telemetry-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -

# NetBox API token (used by inventory-connector)
kubectl create secret generic netbox-token \
  --from-literal=token=<your-netbox-token> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -
```

### 2. Deploy OCG

```sh
# Hash of the Doris root password, as stored in doris-admin-secret.
DORIS_ROOT_HASH=$(printf '%s' '<doris-root-password>' | openssl dgst -sha1 -binary | openssl dgst -sha1 | awk '{print "*" toupper($NF)}')

helm upgrade --install ocg helm/ \
  --namespace <namespace> \
  --create-namespace \
  --set "doris.feSpec.initialRootPasswordHash=${DORIS_ROOT_HASH}" \
  --timeout 20m
```

The hash gives `root` its password from the first Doris start. The chart stores the hash in a ConfigMap, so use a long random password.

The `doris` subchart runs a provisioning Job as a Helm hook (`post-install,post-upgrade`). The Job waits for the Doris frontend (FE) and logs in as `root` with `doris-admin-secret`. It creates the database `ocg` and the user `ocg_telemetry`. It grants that user rights on `ocg` only. The Job is safe to run again.

Do not use `--wait`. Helm would wait for the services before it runs the hook, and the services wait for the Job.

Helm waits for the hook Job by itself, up to `--timeout`. Set `--timeout` above `doris.provisioning.timeoutSeconds`. Without `--wait`, the command returns when the Job is done, not when every pod is ready. Check the pods with `kubectl get pods`.

The services start at the same time and retry until the database, users and grants exist. A few init-container restarts during the first install are normal.

If the Job fails, the install fails and the running services stay up. The failed Job stays in the cluster for its log. Fix the cause and run the same command again. Helm deletes the failed Job first. The hook Job is not in the release manifest. `helm uninstall` does not remove a failed Job, so delete it yourself.

### Names that several charts share

Set database, user, and Secret names once, under `global` in `helm/values.yaml`:

| Value | Used by |
| --- | --- |
| `global.postgresql.users.<service>` | `postgresql` creates each role and its own database. The service named `<service>` uses its entry. `database` is optional and defaults to the role name. |
| `global.doris.database` | `doris` creates it. `telemetry-store` migrates it. |
| `global.doris.users.<service>` | `doris` creates each user. `telemetry-store` uses its entry. |

Each entry has a `name` and a `passwordSecret`. A value set on a single chart still wins over `global`, so a service can point at another database or user. The key under `users` MUST be the chart name of the service.

To rename the Doris user, change one value. Create the new Secret first:

```sh
helm upgrade ocg helm/ -n <namespace> -f <values file> \
  --set global.doris.users.telemetry-store.name=<new-user> \
  --set global.doris.users.telemetry-store.passwordSecret=<new-secret>
```

The old user keeps its rights and its password, because the chart never drops a user. Remove it by hand when no service uses it. In Doris run `DROP USER '<old-user>'@'%'`. In PostgreSQL run `DROP ROLE <old-role>` after you reassign or drop what it owns.

### Service URLs

The charts find each other by Service name, built from the release name. You set no URL:

| Caller | Target |
| --- | --- |
| `data-ingestion` | `http://<release>-telemetry-store:8080` and `http://<release>-inventory-store:8080` |
| `inventory-connector` | `<release>-data-ingestion:9090` |
| `otelcol` | `<release>-data-ingestion:9090` |

The name follows the Service naming rule of each chart. The ports are the defaults of the target charts: 8080 for the stores and 9090 for the data-ingestion gRPC port. If a chart sets `fullnameOverride`, `nameOverride` or a different `service.port`, set the matching URL on the caller: `data-ingestion.telemetryStore.baseURL`, `data-ingestion.inventoryStore.baseURL`, `inventory-connector.grpc.endpoint`, or `otelcol.dataIngestionEndpoint`.

### Upgrading from the previous chart

Read this before you upgrade a release that was installed with the previous chart.

- **Do not use `--reuse-values`.** The new `global` values are missing from the old release, so the `required` checks fail. Pass your values file with `-f` instead.
- **The services use their own roles.** `inventory-store` and `data-ingestion` no longer connect as the owner role `ocg` with `postgres-secret`. Create the two role Secrets first, as the Secrets section shows. Tables that the owner role created stay in the old database. See the next item.
- **Each PostgreSQL service has its own database.** `inventory-store` uses `ocg_inventory` and `data-ingestion` uses `ocg_ingestion`. The shared `ocg` database and `global.postgresql.database` are gone. The chart does not migrate data, so use a fresh install or copy the data with `pg_dump` and `pg_restore`.
- **`data-ingestion` now uses `sslmode=require`.** It was `disable`. An external PostgreSQL without TLS needs `data-ingestion.database.sslmode=disable` again.
- **The Doris replication number follows the BE count.** The default was `3`. It is now the BE count, at most 3. A standalone `telemetry-store` against three BEs needs `env.DORIS_REPLICATION_NUM=3`.
- **The telemetry-store Secret values are gone.** See below.

#### The old telemetry-store values

The values `dorisSecretName`, `dorisReadSecretName` and `dorisMigratorSecretName` no longer exist. The chart builds the connection strings itself. Delete the three `telemetry-store-doris-*` Secrets after the upgrade. The user and Secret names now come from `global.doris.users.telemetry-store`, so you set nothing on the telemetry-store chart.

### Rotate a password

Update the Secret, then run `helm upgrade` for Doris, because the hook Job runs again. Restart the pods for PostgreSQL:

```sh
helm upgrade ocg helm/ -n <namespace> -f <values file> --timeout 20m
kubectl rollout restart deployment -n <namespace> -l app.kubernetes.io/instance=ocg
```

Rotating the Doris `root` password alone fails with "the FE rejected the root password". The Job logs in with the new Secret password, and `root` still has the old one. Set the new password in Doris first with `SET PASSWORD`. Then update the Secret and `doris.feSpec.initialRootPasswordHash`, and upgrade.

### Doris access notes

- `root` has its password from the first Doris start (`doris.feSpec.initialRootPasswordHash`). The NetworkPolicy is defense in depth. Only these can reach the FE: the Doris pods, the operator, the provisioning Job and telemetry-store. It works only if your CNI enforces NetworkPolicy.
- Set `doris.networkPolicy.operatorNamespace` to the namespace of the Doris operator (default `doris-operator`). A wrong value stops the operator from registering backends (BEs). Add other clients with `doris.networkPolicy.extraClients`.
- The operator and the BEs log in with `doris-admin-secret` (`authSecret`). Without it they cannot register, because `root` has a password.
- The hash is stored in a ConfigMap. Use a long random root password, and limit who can read ConfigMaps. The FE accepts `root` without a password on the loopback address inside the FE pod, so limit `pods/exec` on that pod.

### Doris size

Set `global.doris.beReplicas` to the number of Doris BEs. The chart creates that many BEs, and telemetry-store uses the same number, at most 3, as the table replication number. This is the one value where `global` wins over the chart: `doris.beSpec.replicas` applies only when `global.doris.beReplicas` is unset, so the two cannot disagree. Doris cannot create a table with more replicas than BEs. Set `telemetry-store.env.DORIS_REPLICATION_NUM` only to override it.

## Brownfield CD system integration (ArgoCD, Flux)

Every component in the chart exposes a `customAnnotations` map. Set it to inject CD-system-specific metadata — such as ArgoCD sync-wave annotations — into the Kubernetes resources the chart generates, without forking or post-processing the chart.

```yaml
# values-argocd.yaml — example with ArgoCD sync waves
postgresql:
  customAnnotations:
    argocd.argoproj.io/sync-wave: "0"
doris:
  customAnnotations:
    argocd.argoproj.io/sync-wave: "0"
data-ingestion:
  customAnnotations:
    argocd.argoproj.io/sync-wave: "1"
```

A standard `helm install` without any CD-specific values passes without errors — `customAnnotations` defaults to `{}` for all components.
