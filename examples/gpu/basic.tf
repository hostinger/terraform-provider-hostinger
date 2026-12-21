# GPU instance example: look up a pool, an instance type and an OS template in the
# catalog by name, then run an instance on them.
#
# GPU instances are billed hourly in credits, from the moment they are created until
# `terraform destroy` has finished.

terraform {
  required_providers {
    hostinger = {
      source = "hostinger/hostinger"
    }
  }
}

variable "api_token" {
  description = "Hostinger API token."
  type        = string
  sensitive   = true
}

variable "ssh_public_key" {
  description = "SSH public key to add to the instance, e.g. the content of ~/.ssh/id_ed25519.pub."
  type        = string
}

provider "hostinger" {
  api_token = var.api_token
}

data "hostinger_gpu_pools" "all" {}

locals {
  pool = one([for pool in data.hostinger_gpu_pools.all.pools : pool if pool.name == "NVIDIA GeForce RTX 4090 (NL1)"])
}

data "hostinger_gpu_instance_types" "pool" {
  pool_id = local.pool.id
}

locals {
  instance_type = one([for type in data.hostinger_gpu_instance_types.pool.instance_types : type if type.name == "Medium"])
}

data "hostinger_gpu_os_templates" "instance_type" {
  pool_id          = local.pool.id
  pool_instance_id = local.instance_type.id
}

locals {
  os_template = one([for template in data.hostinger_gpu_os_templates.instance_type.os_templates : template if template.name == "Ubuntu 24.04"])
}

resource "hostinger_gpu_instance" "train" {
  name             = "train-1"
  pool_instance_id = local.instance_type.id
  os_template_id   = local.os_template.id
  public_keys      = [trimspace(var.ssh_public_key)]
}

output "instance_id" {
  value = hostinger_gpu_instance.train.id
}

output "price_per_hour" {
  description = "Hourly price of the instance in credits."
  value       = local.instance_type.price_per_hour
}

output "ssh_command" {
  value = "ssh -p ${hostinger_gpu_instance.train.ssh_port} ${hostinger_gpu_instance.train.ssh_username}@${hostinger_gpu_instance.train.ssh_hostname}"
}
