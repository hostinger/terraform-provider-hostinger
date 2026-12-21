# Hostinger Provider

The **Hostinger Terraform Provider** lets you provision and manage Virtual Private Servers (VPS) on Hostinger via Terraform.

Easily automate server provisioning, add SSH keys, run post-install scripts, and manage compute across multiple data centers — all backed by Hostinger’s public API.

---

## Example Usage

```hcl
provider "hostinger" {
  api_token = "your_hostinger_api_token"
}

resource "hostinger_vps" "web" {
  plan              = "hostingercom-vps-kvm2-usd-1m"
  data_center_id    = 13
  template_id       = 1002
  hostname          = "example.hostinger-vps.com"
  password          = "SecurePassword123!"
}
```

---

## Resources

| Name | Description |
|------|-------------|
| `hostinger_vps` | Provision and manage a VPS instance |
| `hostinger_vps_post_install_script` | Create a reusable post-install script |
| `hostinger_vps_ssh_key` | Add an SSH key to a VPS |
| `hostinger_vps_firewall` | Manage a firewall with accept rules |
| `hostinger_vps_firewall_activation` | Activate a firewall on a VPS and sync rule changes |
| `hostinger_gpu_instance` | Run an hourly-billed GPU instance |

---

## Data Sources

| Name | Description |
|------|-------------|
| `hostinger_vps_templates` | List all available OS templates |
| `hostinger_vps_data_centers` | List all available data centers |
| `hostinger_vps_plans` | List all available VPS plans |
| `hostinger_gpu_pools` | List all available GPU pools |
| `hostinger_gpu_instance_types` | List the instance types a GPU pool offers |
| `hostinger_gpu_os_templates` | List the OS templates available for a GPU instance type |

