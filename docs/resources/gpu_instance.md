# hostinger_gpu_instance

The `hostinger_gpu_instance` resource runs a GPU instance on Hostinger: an instance type from a GPU pool with an OS template installed on it.

GPU instances are **billed hourly in credits** from the moment they are created until they are destroyed, and the account needs enough credits for the first hour. To make that predictable, the resource waits on both ends:

- `terraform apply` returns once the instance is `running` and its SSH credentials are available.
- `terraform destroy` returns once the instance is gone, not when the delete request was accepted.

The Hostinger API has no endpoint to change a GPU instance, so **every argument replaces the instance** when it changes.

---

## Example Usage

```hcl
resource "hostinger_gpu_instance" "train" {
  name             = "train-1"
  pool_instance_id = 168
  os_template_id   = 1
  public_keys      = ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA user@laptop"]
}

output "ssh_command" {
  value = "ssh -p ${hostinger_gpu_instance.train.ssh_port} ${hostinger_gpu_instance.train.ssh_username}@${hostinger_gpu_instance.train.ssh_hostname}"
}
```

The IDs come from the catalog data sources: [`hostinger_gpu_pools`](../data-sources/gpu_pools.md), [`hostinger_gpu_instance_types`](../data-sources/gpu_instance_types.md) and [`hostinger_gpu_os_templates`](../data-sources/gpu_os_templates.md). See [`examples/gpu/basic.tf`](../../examples/gpu/basic.tf) for a configuration that looks them up by name.

---

## Argument Reference

- `name` – (Required, ForceNew) Name of the instance, unique among the GPU instances of the account. 3–128 characters: letters, numbers, dashes and underscores.
- `pool_instance_id` – (Required, ForceNew) ID of the instance type to run.
- `os_template_id` – (Required, ForceNew) ID of the OS template to install. It has to be available for the chosen instance type.
- `public_keys` – (Optional, ForceNew) Up to 10 SSH public keys in OpenSSH format to add to the instance when it is created. Keys must not have leading or trailing whitespace, so wrap `file()` in `trimspace()`. If omitted, the keys found on the instance are recorded.

> **Note:** `public_keys` is used when the instance is created and is not compared with the instance afterwards. Keys cannot be changed on an existing instance through the API, and a difference in how the API returns a key should never plan the replacement of a running instance.

---

## Attributes Reference

- `id` – ID of the GPU instance.
- `status` – Current status of the instance, for example `running`, `insufficient_funds` or `error`.
- `pool_id` – ID of the GPU pool the instance runs in.
- `ssh_hostname` – Hostname to connect to over SSH.
- `ssh_port` – Port to connect to over SSH.
- `ssh_username` – Username to connect with over SSH.
- `ssh_password` – (Sensitive) Password of the SSH user.

The `ssh_*` attributes are empty while the instance is not provisioned. `ssh_password` is stored in the Terraform state, so protect the state accordingly.

---

## Instances that disappear

Hostinger can destroy an instance on its own, for example when the account runs out of credits. An instance that no longer exists, or that the API reports as `destroyed`, is removed from state on the next refresh; the following `terraform apply` then plans to create it again. An instance that still exists in another status, such as `insufficient_funds`, stays in state with that `status`.

If creating an instance fails after the API has accepted it (for example it ends up in status `error`), the instance stays in state as tainted, so the next `terraform apply` destroys it before creating a new one.

A create request is never sent twice. If the API answers it with a server error, the provider checks for up to two minutes whether the instance was created anyway. If it was, the instance is tracked and the apply continues with a warning; if not, the apply fails with the API's error.

---

## Timeouts

- `create` – (Default `30m`) How long to wait for a new instance to be running with credentials available.
- `delete` – (Default `15m`) How long to wait for an instance to become deletable and then to be gone.

```hcl
resource "hostinger_gpu_instance" "train" {
  # ...

  timeouts {
    create = "45m"
  }
}
```

---

## Import

Existing GPU instances can be imported using their numeric instance ID:

```bash
terraform import hostinger_gpu_instance.train 6325
```

After importing, run `terraform state show hostinger_gpu_instance.train` and copy `name`, `pool_instance_id` and `os_template_id` into your configuration. Either omit `public_keys` or use the keys exactly as shown in state: a different value replaces the instance.
