# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "aws_instance" "web" {
  ami                    = var.ami_id
  instance_type          = var.instance_type
  subnet_id              = aws_subnet.public.id
  tags                   = merge(local.common_tags, { Name = "web" })
  vpc_security_group_ids = [aws_security_group.web.id]

  lifecycle {
    create_before_destroy = true
    ignore_changes        = [ami]
  }
}
