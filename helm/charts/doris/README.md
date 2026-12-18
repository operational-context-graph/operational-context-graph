# doris

This subchart owns the `DorisCluster` resource for the telemetry store. It also provisions the Doris database, users, and grants.

## What the chart creates

| Resource | Purpose |
| --- | --- |
| `DorisCluster` | The operator creates the frontend (FE) and backend (BE) pods from it. |
| ConfigMaps | Hold the FE and BE configuration files. |
| Provisioning `Job` | Creates the database, users, and grants. |
| `NetworkPolicy` | Limits which pods can reach the FE. |

The Doris operator MUST be installed first. The operator cannot create databases or users, so the Job does it.

## Provisioning flow

Helm checks the database and user names when it renders the chart. A bad name fails `helm install` and `helm template` before any Job runs. The chart rejects:

- a database or user name with characters other than letters, digits, and underscore, or one that starts with a digit;
- a database that is a system database (`information_schema`, `mysql`, `__internal_schema`);
- a user named `root` or `admin`, or a user name that appears twice (ignoring case).

The Job runs the SQL against the FE service `<release>-doris-fe-service` on port 9030. It uses the FE image, which includes the `mysql` client.

1. **Validate passwords.** The Job reads the passwords from Secrets, so it checks them at run time. It rejects a password with characters outside the allowed set (see Secrets). Each service password MUST differ from the root password. The Job does not check this.
2. **Wait.** The Job logs in as `root` with the admin Secret and runs `SHOW DATABASES` until the FE answers. This check needs no BE. It retries only while the FE is unreachable. If the FE rejects the password (error 1045), the Job fails at once. The Secret does not match the hash (see Root password).
3. **Secure the admin user.** Doris ships a built-in `admin` user with no password. The `initial_root_password` setting covers `root` only. The Job gives `admin` the root password, so it cannot bypass the root password.
4. **Create the database.** `CREATE DATABASE IF NOT EXISTS`.
5. **Create each user.** The Job creates the user if it is missing. It then sets the password again, so a rotation applies.
6. **Grant.** Each user gets `ALL` on its own database only. Doris expands this to select, load, alter, create, drop, and show-view rights. The grant is not global, and the user cannot create other databases.

Every step is safe to repeat.

## Root password

`root` has its password from the first FE start. The chart adds `initial_root_password` to `fe.conf` from `feSpec.initialRootPasswordHash`. The value is required when `provisioning.enabled` is `true`. The Job never sets or changes the root password.

The hash is a two-stage SHA-1 of the password. Generate it from the same password you put in the admin Secret:

```sh
printf '%s' "$ROOT_PASSWORD" | openssl dgst -sha1 -binary | openssl dgst -sha1 | awk '{print "*" toupper($NF)}'
```

Pass it at install time, for example `--set feSpec.initialRootPasswordHash='*A00C...'`.

- The hash and the Secret MUST stay in step. If they differ, the operator, the BEs, and the Job cannot log in.
- The hash is stored in a ConfigMap, and it allows offline guessing. Use a long random password and limit who can read ConfigMaps.
- A later `SET PASSWORD` in Doris overwrites the initial password. To rotate the root password, run `SET PASSWORD` in Doris, then update the Secret and the hash. The Job does not rotate it.

## Secrets

You MUST create these Secrets before the install. The chart never stores passwords.

| Secret | Type and keys | Read by |
| --- | --- | --- |
| `provisioning.adminSecret` (default `doris-admin-secret`) | `kubernetes.io/basic-auth`: `username` (`root`), `password` | The Job, the operator, and the BEs |
| Each `provisioning.users[].passwordSecret` | Any type with key `password` | The Job |

The operator and the BEs log in with the admin Secret through `spec.authSecret`. Without it, they cannot register nodes, because `root` has a password from the first start.

Passwords MUST use only `A-Z a-z 0-9 . _ ~ ! * ( ) + , ; : = &` and `-`. Telemetry-store reads the password inside a connection string and parses it as a URL. Other characters fail to parse, and `%41` silently becomes `A`. The Job rejects them before it changes anything.

The character list comes from telemetry-store, and it also keeps quote and backslash out of SQL. The Job escapes every password and user name as a SQL string too, as a second layer. That escaping is not yet tested against a live Doris FE, so keep the list as it is.

## Values

| Value | Default | Meaning |
| --- | --- | --- |
| `feSpec.initialRootPasswordHash` | `""` | Two-stage SHA-1 hash of the root password. Required when `provisioning.enabled` is `true`. |
| `provisioning.enabled` | `true` | Create the Job and set `authSecret`. |
| `provisioning.adminSecret` | `doris-admin-secret` | Secret with the `root` password. It MUST match the hash. |
| `provisioning.database` | `""` | Database to create. Empty uses `global.doris.database`, then `ocg`. Use letters, digits, and underscore. |
| `provisioning.users` | `[]` | List of `name` and `passwordSecret`. Empty uses `global.doris.users`. |
| `provisioning.timeoutSeconds` | `900` | Time to wait for the FE. |
| `provisioning.resources` | 50m CPU, 64Mi request; 250m CPU, 256Mi limit | Resources of the Job container. |
| `networkPolicy.enabled` | `true` | Create the NetworkPolicy. |
| `networkPolicy.operatorNamespace` | `doris-operator` | Namespace of the operator. |
| `networkPolicy.extraClients` | `[]` | More peers allowed on ports 9030 and 8030. |
| `global.doris.beReplicas` | unset | BE count. Overrides `beSpec.replicas`. |
| `beSpec.skipDefaultSystemInit` | `false` | Skip the operator's privileged BE init container. Use it only where it cannot run, such as kind. |

Telemetry-store reads the same `global.doris` values, so the database and user names stay in step.

## Hook and rerun

The Job is a Helm hook (`post-install,post-upgrade`). Helm creates it after the other resources. It does this on every install and upgrade, so the script runs again each time. This applies a rotated password: update the Secret, then run `helm upgrade`.

Helm deletes the old Job before it creates the next one. It also deletes a Job that succeeded. A failed Job stays in the cluster so you can read its log. The hook Job is not in the release manifest. `helm uninstall` does not remove a failed Job, so delete it yourself.

The release name is cut to 45 characters in the Job name, because the `job-name` label allows 63.

## Ordering

Install without `--wait`. Helm waits for all resources to be ready before it runs a post hook. The services wait for the database, so `--wait` would stall until the timeout. Helm waits for the hook Job by itself, up to `--timeout`:

```sh
helm upgrade --install ocg helm/ -n <namespace> --timeout 20m
```

Set `--timeout` above `provisioning.timeoutSeconds`. A failed Job fails the install or upgrade and leaves the release in the `failed` state. Helm keeps the failed Job, so read its logs. Fix the cause and run the same command again. Helm deletes the failed Job first. The Job does not restart the Doris pods. But if you change `provisioning.adminSecret` to another Secret, the operator restarts the FE and BE pods with the new `authSecret`, so point it only at a Secret that holds the current root password.

The services retry until the database and user exist. A few init-container restarts on the first install are normal. Without `--wait`, the command returns when the Job is done, not when every pod is ready. Check the pods with `kubectl get pods`.

## NetworkPolicy

The policy selects the FE pods only. Once a policy selects a pod, it blocks all other ingress.

- The Doris pods of this cluster reach the FE on every port.
- The operator namespace reaches the FE on every port.
- The Job and telemetry-store reach ports 9030 (SQL) and 8030 (stream load).

Set `networkPolicy.operatorNamespace` to the real operator namespace. A wrong value stops the operator from managing the cluster. The policy has no effect if the cluster network plugin does not enforce NetworkPolicy.

The policy is defense in depth. `root` already has a password from the first start, so the policy is not the only control. It limits who can open a SQL connection. The FE accepts `root` without a password on the loopback address inside the FE pod, so limit `pods/exec` on that pod.

## Troubleshooting

Read the log of a failed Job. Helm deletes a Job that succeeded. The log never prints passwords.

```sh
kubectl logs -n <namespace> job/<release>-doris-provision
```

| Symptom | Likely cause |
| --- | --- |
| Job waits and then fails with "FE not ready in time" | The FE is not running, or the policy blocks the Job. The message ends with the last client error. |
| Install fails with `feSpec.initialRootPasswordHash is required` or `must be a two-stage SHA-1 hash` | Set the hash (see Root password). It is `*` and 40 uppercase hex digits. |
| Job fails with "the FE rejected the root password" | The admin Secret does not match `feSpec.initialRootPasswordHash`, or the root password changed in Doris. Make both match the current root password. |
| `invalid password for <user>` | The password has a character outside the allowed set. |
| `invalid user` or `invalid database` at install | Fix the name in the values. Helm checks names before it creates anything. |
| BE stays `0/1` and logs `Access denied for user 'root'` | `provisioning.enabled` is `false`, or the admin Secret does not match the hash. |
| Operator cannot register BEs | `networkPolicy.operatorNamespace` is wrong. |
| `helm upgrade` stalls and then fails with "context deadline exceeded" | `--timeout` is shorter than the time the FE needs. Raise it. Do not use `--wait`. |
| BE init container `default-init` fails with exit code 32 | The cluster forbids `swapoff`, as kind does. Set `beSpec.skipDefaultSystemInit=true` and set `vm.max_map_count=2000000` on the node. |
