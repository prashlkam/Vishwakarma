# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

variable "name" {
  description = "Prefix for every bucket."
  type        = string
  default     = "backups"
}

variable "google_project" {
  description = "Google Cloud project for the archive."
  type        = string
}
