# hostinger_gpu_instance_types

The `hostinger_gpu_instance_types` data source lists the instance types a GPU pool currently offers, ordered by CPU core count.

Each instance type describes its CPU, memory and storage and its hourly price. Its `id` is the `pool_instance_id` of the [`hostinger_gpu_instance`](../resources/gpu_instance.md) resource.

---

## Example Usage

```hcl
data "hostinger_gpu_instance_types" "rtx4090" {
  pool_id = 23
}

output "instance_types" {
  value = data.hostinger_gpu_instance_types.rtx4090.instance_types
}
```

---

## Argument Reference

- `pool_id` – (Required) ID of the GPU pool, from [`hostinger_gpu_pools`](gpu_pools.md).

---

## Attributes Reference

- `instance_types` – A list of instance types, each with:
  - `id` – The instance type ID (used in `pool_instance_id`).
  - `name` – The instance type name (e.g., `Medium`).
  - `description` – What the instance type is suited for (may be empty).
  - `cpu_cores` – Number of CPU cores.
  - `ram` – Total RAM in bytes.
  - `storage` – Total storage in bytes.
  - `price_per_hour` – Hourly price in credits.
