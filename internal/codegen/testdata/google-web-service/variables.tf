# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

variable "project_id" {
  description = "Google Cloud project to deploy into."
  type        = string
}

variable "region" {
  description = "Region for regional resources."
  type        = string
  default     = "europe-west1"
}

variable "service_name" {
  description = "Prefix for every name."
  type        = string
  default     = "web-service"
}

variable "machine_type" {
  description = "Machine type of the web servers."
  type        = string
  default     = "e2-small"
}

variable "instance_count" {
  description = "How many web servers to run."
  type        = number
  default     = 2
}
