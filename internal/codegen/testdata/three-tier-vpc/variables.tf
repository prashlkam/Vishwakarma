# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

variable "region" {
  description = "AWS region to deploy into."
  type        = string
  default     = "ap-south-1"
}

variable "vpc_cidr" {
  description = "CIDR block for the VPC."
  type        = string
  default     = "10.0.0.0/16"
}

variable "environment" {
  description = "Deployment environment name, used for tagging."
  type        = string
}

variable "instance_type" {
  description = "EC2 instance type for the web tier."
  type        = string
  default     = "t3.micro"
}

variable "ami_id" {
  description = "AMI to launch the web tier from."
  type        = string
}
