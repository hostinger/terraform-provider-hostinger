# hostinger_gpu_pools

The `hostinger_gpu_pools` data source lists the GPU pools available on Hostinger, ordered by name.

A pool serves GPUs of one model from a single region. Use a pool's `id` with [`hostinger_gpu_instance_types`](gpu_instance_types.md) to see what can be run in it.

---

## Example Usage

```hcl
data "hostinger_gpu_pools" "all" {}

output "available_pools" {
  value = [for pool in data.hostinger_gpu_pools.all.pools : pool.name if pool.is_available]
}
```

---

## Attributes Reference

- `pools` – A list of GPU pools, each with:
  - `id` – The pool ID.
  - `name` – The pool name (e.g., `NVIDIA GeForce RTX 4090 (NL1)`).
  - `gpus` – Number of GPUs per instance.
  - `vram` – Total VRAM in bytes.
  - `is_available` – Whether the pool currently has capacity for new instances.
  - `region_id` – ID of the region the pool is served from (`0` if unknown).
  - `region_name` – Name of the region (may be empty).
  - `city` – City the pool is served from.
  - `country` – ISO 3166-1 alpha-2 country code of the region.
