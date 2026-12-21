# hostinger_gpu_os_templates

The `hostinger_gpu_os_templates` data source lists the OS templates that can be installed on a GPU instance type.

Each template's `id` can be used in the `os_template_id` field of the [`hostinger_gpu_instance`](../resources/gpu_instance.md) resource.

---

## Example Usage

```hcl
data "hostinger_gpu_os_templates" "medium" {
  pool_id          = 23
  pool_instance_id = 168
}

output "os_templates" {
  value = data.hostinger_gpu_os_templates.medium.os_templates
}
```

---

## Argument Reference

- `pool_id` – (Required) ID of the GPU pool, from [`hostinger_gpu_pools`](gpu_pools.md).
- `pool_instance_id` – (Required) ID of the instance type, from [`hostinger_gpu_instance_types`](gpu_instance_types.md).

---

## Attributes Reference

- `os_templates` – A list of OS templates, each with:
  - `id` – The template ID (used in `os_template_id`).
  - `name` – The template name (e.g., `Ubuntu 24.04`, `Ollama`).
  - `kb_url` – Link to documentation about the template.
