# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

output "load_balancer_dns_name" {
  description = "Address of the service."
  value       = module.service.dns_name
}

output "backup_bucket_arn" {
  description = "ARN of the backup bucket."
  value       = module.backup.arn
}
