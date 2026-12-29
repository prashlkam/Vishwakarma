# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

variable "subscription_id" {
  description = "Azure subscription to deploy into."
  type        = string
}

variable "location" {
  description = "Azure region."
  type        = string
  default     = "westeurope"
}

variable "project_name" {
  description = "Prefix for every name."
  type        = string
  default     = "shop"
}

variable "admin_cidr" {
  description = "Address range that may connect with SSH."
  type        = string
}

variable "ssh_public_key" {
  description = "Public key for the azureuser account."
  type        = string
}

variable "vm_size" {
  description = "Size of the virtual machine."
  type        = string
  default     = "Standard_B2s"
}
