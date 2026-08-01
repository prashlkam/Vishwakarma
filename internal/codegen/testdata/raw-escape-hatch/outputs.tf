# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

output "security_group_id" {
  description = "ID of the web security group."
  value       = aws_security_group.web.id
}
