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

The Job runs the SQL against the FE service `<release>-doris-fe-service` on port 9030. It uses the FE image, which includes the `mysql` client.

1. **Validate.** The Job checks the database and user names. It rejects passwords with characters outside the allowed set (see Secrets).
2. **Wait.** The Job polls the FE with `SHOW DATABASES` until it answers. This check needs no BE.
3. **Set the root password.** On the first run, `root` has no password. The Job sets it from `provisioning.adminSecret`. Later runs find it already set.
   Doris also ships a built-in `admin` user with no password. The Job gives it the same password as `root`, so it cannot bypass the root password.
4. **Create the database.** `CREATE DATABASE IF NOT EXISTS`.
5. **Create each user.** The Job creates the user if it is missing. It then sets the password again, so a rotation applies.
6. **Grant.** Each user gets `ALL` on its own database only. Doris expands this to select, load, alter, create, drop, and show-view rights. The grant is not global, and the user cannot create other databases.

Every step is safe to repeat.

## Secrets

You MUST create these Secrets before the install. The chart never stores passwords.

| Secret | Type and keys | Read by |
| --- | --- | --- |
| `provisioning.adminSecret` (default `doris-admin-secret`) | `kubernetes.io/basic-auth`: `username` (`root`), `password` | The Job, the operator, and the BEs |
| Each `provisioning.users[].passwordSecret` | Any type with key `password` | The Job |

The operator and the BEs log in with the admin Secret through `spec.authSecret`. Without it, they cannot register nodes once `root` has a password.

Passwords MUST use only `A-Z a-z 0-9 . _ ~ ! * ( ) + , ; : = &` and `-`. Telemetry-store reads the password inside a connection string and parses it as a URL. Other characters fail to parse, and `%41` silently becomes `A`. The Job rejects them before it changes anything.

## Values

| Value | Default | Meaning |
| --- | --- | --- |
| `provisioning.enabled` | `true` | Create the Job and set `authSecret`. |
| `provisioning.adminSecret` | `doris-admin-secret` | Secret for the `root` user. |
| `provisioning.database` | `""` | Database to create. Empty uses `global.doris.database`, then `ocg`. Use letters, digits, and underscore. |
| `provisioning.users` | `[]` | List of `name` and `passwordSecret`. Empty uses `global.doris.users`. |
| `provisioning.rerunToken` | `""` | Change it to run the Job again. |
| `provisioning.timeoutSeconds` | `900` | Time to wait for the FE. |
| `networkPolicy.enabled` | `true` | Create the NetworkPolicy. |
| `networkPolicy.operatorNamespace` | `doris-operator` | Namespace of the operator. |
| `networkPolicy.extraClients` | `[]` | More peers allowed on ports 9030 and 8030. |
| `global.doris.beReplicas` | unset | BE count. Overrides `beSpec.replicas`. |
| `beSpec.skipDefaultSystemInit` | `false` | Skip the operator's privileged BE init container. Use it only where it cannot run, such as kind. |

Telemetry-store reads the same `global.doris` values, so the database and user names stay in step.

## Job naming and rerun

A Job spec is immutable. The Job name ends with a checksum of its inputs: database, users, Secret names, FE image, and `rerunToken`. A changed input creates a new Job, and Helm removes the old one.

Helm cannot see Secret contents. To apply a rotated password, update the Secret and change `provisioning.rerunToken`:

```sh
helm upgrade ocg helm/ -n <namespace> --reuse-values \
  --set doris.provisioning.rerunToken=<new-value>
```

An upgrade with unchanged inputs creates no new Job. A new chart version also creates a new Job, because the chart version is part of the name.

The name also covers the script, the timeout, the image and the admin Secret name. The release name is cut to 38 characters in the Job name, because the `job-name` label allows 63.

## Ordering

The Job is a regular Job, not a Helm hook. A post-install hook cannot work with `--wait`, because the services wait for the database. Install with `--wait --wait-for-jobs`:

```sh
helm upgrade --install ocg helm/ -n <namespace> --wait --wait-for-jobs --timeout 15m
```

A failed Job fails the install. The failed Job stays in the cluster, and the same command does not run it again. Fix the cause, then delete the Job or change `provisioning.rerunToken`:

```sh
kubectl delete job -n <namespace> -l app.kubernetes.io/instance=<release>,app.kubernetes.io/component=provisioning
```

Then run the same `helm upgrade` again. The services retry until the database and user exist. A few init-container restarts on the first install are normal.

## NetworkPolicy

The policy selects the FE pods only. Once a policy selects a pod, it blocks all other ingress.

- The Doris pods of this cluster reach the FE on every port.
- The operator namespace reaches the FE on every port.
- The Job and telemetry-store reach ports 9030 (SQL) and 8030 (stream load).

Set `networkPolicy.operatorNamespace` to the real operator namespace. A wrong value stops the operator from managing the cluster. The policy has no effect if the cluster network plugin does not enforce NetworkPolicy.

The policy narrows the time before the Job sets the root password. It does not remove it. The FE also trusts `root` without a password on loopback, so limit `pods/exec` on the FE pod.

## Troubleshooting

Read the Job log. It never prints passwords.

```sh
kubectl logs -n <namespace> job/<release>-doris-provision-<checksum>
```

| Symptom | Likely cause |
| --- | --- |
| Job waits and then fails with "FE not ready in time" | The FE is not running, or the policy blocks the Job. |
| `invalid password for <user>` | The password has a character outside the allowed set. |
| BE stays `0/1` and logs `Access denied for user 'root'` | `provisioning.enabled` is `false` or the admin Secret has the wrong password. |
| Operator cannot register BEs | `networkPolicy.operatorNamespace` is wrong. |
| The same `helm upgrade` fails again after you fixed a Secret | The failed Job still exists. Delete it or change `provisioning.rerunToken`. |
| BE init container `default-init` fails with exit code 32 | The cluster forbids `swapoff`, as kind does. Set `beSpec.skipDefaultSystemInit=true` and set `vm.max_map_count=2000000` on the node. |
