# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

variable "ingress_ports" {
  description = "TCP ports to open to the VPC."
  type        = list(number)
  default     = [80, 443]
}

variable "bucket_names" {
  description = "Buckets to create."
  type        = set(string)
  default     = ["logs", "artifacts"]
}
