variable "name" {
  description = "Name of the service."
  type        = string
}

variable "vpc_id" {
  description = "VPC the service runs in."
  type        = string
}

variable "subnet_ids" {
  description = "Subnets for the load balancer."
  type        = list(string)
}

variable "client_security_group_id" {
  description = "Security group whose members may connect."
  type        = string
}

variable "ports" {
  description = "TCP ports to accept connections on."
  type        = list(number)
  default     = [443]
}

variable "log_bucket" {
  description = "Bucket for access logs. Logging is off without one."
  type        = string
  default     = null
}
