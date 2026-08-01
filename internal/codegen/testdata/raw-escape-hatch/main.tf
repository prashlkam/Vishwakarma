# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "aws_s3_bucket" "managed" {
  for_each = var.bucket_names
  bucket   = each.value
}

resource "aws_vpc" "main" {
  cidr_block = "10.0.0.0/16"
}

resource "aws_security_group" "web" {
  name        = "web"
  description = "Ports opened via a dynamic block, which has no visual form."
  vpc_id      = aws_vpc.main.id

  dynamic "ingress" {
    for_each = var.ingress_ports
    content {
      from_port   = ingress.value
      to_port     = ingress.value
      protocol    = "tcp"
      cidr_blocks = [aws_vpc.main.cidr_block]
    }
  }

  depends_on = [aws_vpc.main]
}
