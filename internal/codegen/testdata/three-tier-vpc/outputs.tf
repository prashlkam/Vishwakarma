# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

output "vpc_id" {
  description = "ID of the VPC."
  value       = aws_vpc.main.id
}

output "public_subnet_id" {
  description = "ID of the public subnet."
  value       = aws_subnet.public.id
}

output "web_public_ip" {
  description = "Public IP address of the web instance."
  value       = aws_instance.web.public_ip
}

output "assets_bucket" {
  description = "Name of the assets bucket."
  value       = aws_s3_bucket.assets.bucket
}
