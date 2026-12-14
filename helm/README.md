# Operational Context Graph (OCG) Helm Chart

Umbrella chart that deploys the full Operational Context Graph stack into a Kubernetes namespace.

## Cluster setup (once per cluster)

### 1. Install the Doris Operator

The Doris Operator is a cluster-scoped controller with its own lifecycle. Install it once per cluster before deploying OCG:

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

### 2. Install the CloudNativePG Operator

The CloudNativePG Operator manages the PostgreSQL cluster. Install it once per cluster:

```sh
helm install cnpg cloudnative-pg \
  --repo https://cloudnative-pg.github.io/charts \
  --namespace cnpg-system \
  --create-namespace
```

## Namespace setup (per environment)

### 1. Create secrets

All secrets must exist in the target namespace before running `helm install`. No credentials are passed as Helm values.

**PostgreSQL — bootstrap owner** (used by CloudNativePG to initialize the cluster and by the `postgresql-init` Job to create application users):

```sh
kubectl create secret generic postgres-secret \
  --from-literal=username=ocg \
  --from-literal=password=<bootstrap-owner-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -
```

**PostgreSQL — application users** (created by the `postgresql-init` Job; consumed by inventory-store and data-ingestion):

```sh
kubectl create secret generic postgres-inventory-secret \
  --from-literal=password=<ocg-inventory-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -

kubectl create secret generic postgres-ingestion-secret \
  --from-literal=password=<ocg-ingestion-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -
```

**Doris — root user** (used by the `doris-init` Job to create application users):

```sh
kubectl create secret generic doris-admin-secret \
  --from-literal=password=<doris-root-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -
```

**Doris — application user** (created by the `doris-init` Job; consumed by telemetry-store for stream load, queries, and migrations):

```sh
kubectl create secret generic doris-telemetry-secret \
  --from-literal=password=<ocg-telemetry-password> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -
```

**NetBox API token** (used by inventory-connector):

```sh
kubectl create secret generic netbox-token \
  --from-literal=token=<your-netbox-token> \
  -n <namespace> --dry-run=client -o yaml | kubectl apply -f -
```

### 2. Deploy OCG

Install the full stack with a single command:

```sh
helm upgrade --install ocg helm/ \
  --namespace <namespace> \
  --create-namespace \
  --set postgresql.init.adminSecret=postgres-secret \
  --set 'postgresql.init.users[0].name=ocg_inventory' \
  --set 'postgresql.init.users[0].passwordSecret=postgres-inventory-secret' \
  --set 'postgresql.init.users[0].databases={ocg}' \
  --set 'postgresql.init.users[1].name=ocg_ingestion' \
  --set 'postgresql.init.users[1].passwordSecret=postgres-ingestion-secret' \
  --set 'postgresql.init.users[1].databases={ocg}' \
  --set doris.init.adminSecret=doris-admin-secret \
  --set 'doris.init.users[0].name=ocg_telemetry' \
  --set 'doris.init.users[0].passwordSecret=doris-telemetry-secret' \
  --set 'doris.init.users[0].databases={ocg}' \
  --set telemetry-store.doris.passwordSecret.name=doris-telemetry-secret \
  --set inventory-connector.netbox.baseURL=<netbox-url> \
  --wait \
  --wait-for-jobs \
  --timeout 15m
```

Always pass `--wait` and `--wait-for-jobs`. The command then returns only after every service is ready and the database Jobs have finished. It exits with an error if a Job fails or a service never starts. Without `--wait`, Helm returns while the services are still starting. Without `--wait-for-jobs`, Helm does not watch the Jobs. A failed Job then goes unnoticed on an upgrade that leaves the Deployments unchanged.

A first install can take several minutes while the database clusters start. Helm's default `--timeout` is 5 minutes, so set `--timeout 15m` or higher.

Or supply these via a `values.yaml` override file:

```yaml
postgresql:
  init:
    adminSecret: postgres-secret
    users:
      - name: ocg_inventory
        passwordSecret: postgres-inventory-secret
        databases: [ocg]
      - name: ocg_ingestion
        passwordSecret: postgres-ingestion-secret
        databases: [ocg]

doris:
  init:
    adminSecret: doris-admin-secret
    users:
      - name: ocg_telemetry
        passwordSecret: doris-telemetry-secret
        databases: [ocg]

telemetry-store:
  doris:
    passwordSecret:
      name: doris-telemetry-secret

inventory-connector:
  netbox:
    baseURL: <netbox-url>
```

```sh
helm upgrade --install ocg helm/ \
  --namespace <namespace> \
  --create-namespace \
  --wait \
  --wait-for-jobs \
  --timeout 15m \
  -f my-values.yaml
```

## Uninstall and reinstall

The chart keeps the database custom resources (CRs) and the Doris ConfigMaps. Each carries `helm.sh/resource-policy: keep`. `helm uninstall` leaves these resources, and the data, in the namespace:

- `Cluster` CR `<release>-postgresql`
- `DorisCluster` CR `<release>-doris`
- ConfigMaps `<release>-doris-fe-config` and `<release>-doris-be-config`

A later `helm install` fails with an ownership error while these resources exist. Choose one of the following.

To keep the data, adopt the resources into the new release. Replace `<release>` and `<namespace>`:

```sh
kubectl annotate cluster.postgresql.cnpg.io/<release>-postgresql -n <namespace> \
  meta.helm.sh/release-name=<release> meta.helm.sh/release-namespace=<namespace> --overwrite
kubectl annotate dorisclusters.doris.selectdb.com/<release>-doris -n <namespace> \
  meta.helm.sh/release-name=<release> meta.helm.sh/release-namespace=<namespace> --overwrite
kubectl annotate configmap/<release>-doris-fe-config configmap/<release>-doris-be-config -n <namespace> \
  meta.helm.sh/release-name=<release> meta.helm.sh/release-namespace=<namespace> --overwrite
```

To discard the data, delete the resources. This destroys the databases and their volumes:

```sh
kubectl delete cluster.postgresql.cnpg.io/<release>-postgresql -n <namespace>
kubectl delete dorisclusters.doris.selectdb.com/<release>-doris -n <namespace>
kubectl delete configmap/<release>-doris-fe-config configmap/<release>-doris-be-config -n <namespace>
```

### Upgrade from the hook-based release

Earlier versions of this chart created the CRs and ConfigMaps as Helm hooks. Helm does not track hook resources, so they carry no release ownership. Upgrading fails with an ownership error on those four resources.

Run the adoption commands above before `helm upgrade`. The resources keep running, so the upgrade does not delete any data.

## Deployment ordering

Helm applies all release resources together. The chart enforces the order through waits and retries, so the operator's command order does not matter. Each stage blocks until the previous stage is complete.

| Stage | Mechanism | Resource | Waits for |
|-------|-----------|----------|-----------|
| 1. Storage | Release resource (`resource-policy: keep`) | `Cluster` CR, `DorisCluster` CR, Doris ConfigMaps | The operators create PostgreSQL and Doris. |
| 2. Provisioning | Release resource (`Job`) | `<release>-postgresql-init-<revision>`, `<release>-doris-init-<revision>` | Each Job polls until its database accepts connections. It then creates databases, users, and grants. |
| 3. Migrations | Init container | `inventory-store` and `data-ingestion` (goose), `telemetry-store` (Doris migrator) | The init container restarts until the Job creates the user. |
| 4. Application | Readiness probe | All service Deployments | Helm `--wait` returns after the probes pass. |

The provisioning Jobs are release resources, not Helm hooks. A post hook would deadlock with `--wait`. Helm waits for the Deployments before it runs post hooks. The Deployments need the Jobs. Each install and upgrade creates a new Job with the release revision in its name. A Job's pod template cannot change after creation. Helm deletes the previous revision's Job. The Jobs are idempotent, so a repeated `helm upgrade` is safe. The Jobs do not change the password of an existing user.

The database CRs are regular release resources, not hooks. Helm patches them on upgrade and never deletes them, so upgrades MUST NOT cause data loss. The `keep` policy also leaves them in place on `helm uninstall`.

During the first install, the service pods briefly show `Init:Error` or `Init:CrashLoopBackOff` until the Jobs finish. This is expected. After a Job fails, `helm install --wait --wait-for-jobs` exits with an error. Inspect it with `kubectl logs job/<release>-postgresql-init-<revision>` or `kubectl logs job/<release>-doris-init-<revision>`. On an upgrade, the running pods keep serving until the new pods become ready. A failed upgrade leaves its failed Job behind, and a later successful upgrade does not remove it. Delete it with `kubectl delete job <name>`.

Do not use `--atomic` on the first install. A failed atomic install runs an uninstall, which leaves the database CRs in place under the `keep` policy.
