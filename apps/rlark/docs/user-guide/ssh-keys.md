# SSH Keys

Use this guide to manage personal public keys in the current tenant for RLark SSH bastion authentication and, optionally, select it when creating a Job.

> **Screenshot note:** Screenshots are from an example environment. Resource names and data are illustrative; your environment will differ.

![SSH Key Management](../images/ui/ssh-key-ui-en.png)

## Add a personal key

1. Open **SSH Keys** in the platform console. **My SSH Keys** shows the keys attached to your account in the selected tenant. Select the **key name** column heading to filter the list by name.
2. Choose **Add Key**, enter a device name such as `Work laptop`, and paste one OpenSSH **public** key. Your private key stays on your machine.
3. Save the key. You can add several devices and rename each key. Names are unique within your account. A public key can be registered only once per tenant.

After deleting a key, you can register it again if it remains unused in the tenant. If a key is missing during a rolling upgrade, refresh the list after the upgrade. Gateway hides keys with incompatible configuration from the list and Job picker. A missing entry does not confirm deletion or revocation. If registration conflicts, the Gateway checks for matching key material without disclosing another member’s records. A match means you need a different key pair, even if you change the device name or key comment. If the console cannot confirm a match, check both your device names and the tenant’s existing registrations.

Only the owner manages a personal key. In the administration console, open **SSH Keys** and select a tenant by name or ID to view its public keys. The operator view omits authentication times and source IPs. Renaming a device leaves its bastion login unchanged. See the [migration guide](../admin-guide/upgrade.md) for historical registrations.

## Give a Worker SSH access

1. Create a Job and open **Common Config**. Turn on **Enable SSH access**.
2. Only your registered keys in this tenant are available. Enabling SSH for a new Job selects them by default. Clear any devices that do not need access.
3. When copying your own Job, only previously selected keys still registered to you are preselected. A copy of someone else’s Job or one with an unknown creator starts with no selections, even when you enable SSH. Select your own keys explicitly.
4. Review the selected keys in the YAML preview and submit the Job.

Selecting or removing keys in **My SSH Keys** does not edit an existing task. When you open an existing Job for editing, its saved keys are shown. Deleted keys cannot be selected for new Jobs or copies. The form refreshes your keys when you return to the window. The Gateway checks new grants on submission. A directory read error is displayed separately.

For built-in Ray-on-Kubernetes workloads, the Agent stores the Task's selected public key in a Task-incarnation-owned Secret, mounts its `authorized_key` item read-only at `/var/run/rlark/ssh/authorized_key` in each main container, and starts `rlark-tools sshd` as an optional supervised service. The mount does not use `subPath`, and `sshd` reopens the file for every authentication attempt. An empty file disables workload key authentication. An SSH service failure can make the Pod unreachable over SSH, but does not stop the Task. This automatic service lifecycle does not apply to Docker, Raw, or arbitrary custom workload implementations.

## Connect through the bastion

1. Open the running Worker in **Job details** and copy its SSH command. The copy button is available when an active personal key is present in the Worker’s SSH environment and the jump host and port are configured.
2. Run the command from a machine where your SSH client can use the corresponding private key. If both your laptop key and your desktop key were selected, both machines use the same command. No key name is required.
3. The bastion verifies the key presented by the client. For each new channel it checks that the key is still valid, verifies the Worker instance and tenant, and applies the current login policy for that key. The Worker independently checks its injected public keys. The command uses the Worker’s SSH port (22 or 2222).

Use the console-provided `account:<account-id>@<tenant-id>`. The SSH Keys page offers a command template with `RLARK_WORKER` as the target Pod name. Prefer the command in Job details for the Worker’s actual port. The copy buttons also work on HTTP through the console’s clipboard fallback.

If the Cluster Agent is reconnecting, the bastion briefly waits for its tunnel before opening the Worker connection. If you see `Target connection unavailable`, check that the Worker is still running and retry after the tunnel recovers. An interrupted SSH session needs a new connection.

## Delete or rotate a key

1. Add the replacement public key and select it in the Job configuration.
2. Verify access with the replacement private key.
3. Delete the old key from **SSH Keys**.
4. Ensure existing Jobs/Tasks have been updated or replaced so their workload SSH configuration no longer contains the old key.

Deleting a personal key blocks new bastion authentication and new channels with that key. When an account or membership is disabled, policy updates can lag. The bastion uses the last applied policy until it receives the update. Open channels may continue running. These operations leave existing Jobs and Tasks unchanged. To rotate Worker access, replace or clear `parameters.authorizedKeys` and allow time for kubelet to propagate the projected file.

## Security Notes

- Collaborators register their own public keys. Use separate private keys for people who need independent revocation.
- Anyone holding a matching private key can authenticate as that SSH username.
- Never upload or place private keys in Job YAML, scripts, or environment variables.
- Do not copy `/var/run/rlark/ssh/authorized_key` into a durable file or configure the SSH service to cache its resolved path or an open file descriptor; doing so prevents rotation and revocation from taking effect.
- Verify the bastion host-key fingerprint before first use and rotate keys regularly.

!!! warning "Current security boundaries"
    RLark does not currently document a durable SSH authentication/connection audit-log location; do not rely on the platform as the system of record for SSH audits. Put the bastion behind external centralized logging and retention controls. Built-in SSO/OIDC integration is not available, so production deployments should enforce identity and access policy through an external SSO/OIDC-aware access proxy or bastion. Within a tenant, use workload SSH keys to control access to individual Workers.

## API reference

See [SSH public keys](../api/reference.md) for the personal key collection, selection directory and tenant selection.
