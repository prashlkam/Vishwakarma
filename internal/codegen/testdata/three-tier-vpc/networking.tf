# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "aws_vpc" "main" {
  cidr_block           = var.vpc_cidr
  enable_dns_hostnames = true
  enable_dns_support   = true
  tags                 = merge(local.common_tags, { Name = "main" })
}

resource "aws_internet_gateway" "main" {
  tags   = merge(local.common_tags, { Name = "main" })
  vpc_id = aws_vpc.main.id
}

resource "aws_route_table" "public" {
  tags   = merge(local.common_tags, { Name = "public" })
  vpc_id = aws_vpc.main.id

  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.main.id
  }
}

resource "aws_security_group" "web" {
  description = "Allow inbound HTTPS and all outbound traffic."
  name        = "web"
  tags        = merge(local.common_tags, { Name = "web" })
  vpc_id      = aws_vpc.main.id

  egress {
    cidr_blocks = ["0.0.0.0/0"]
    description = "All outbound"
    from_port   = 0
    protocol    = "-1"
    to_port     = 0
  }

  ingress {
    cidr_blocks = ["0.0.0.0/0"]
    description = "HTTPS from anywhere"
    from_port   = 443
    protocol    = "tcp"
    to_port     = 443
  }
}

data "aws_availability_zones" "available" {
  state = "available"
}

resource "aws_subnet" "private" {
  availability_zone = data.aws_availability_zones.available.names[1]
  cidr_block        = cidrsubnet(var.vpc_cidr, 8, 1)
  tags              = merge(local.common_tags, { Name = "private" })
  vpc_id            = aws_vpc.main.id
}

resource "aws_subnet" "public" {
  availability_zone       = data.aws_availability_zones.available.names[0]
  cidr_block              = cidrsubnet(var.vpc_cidr, 8, 0)
  map_public_ip_on_launch = true
  tags                    = merge(local.common_tags, { Name = "public" })
  vpc_id                  = aws_vpc.main.id
}

resource "aws_route_table_association" "public" {
  route_table_id = aws_route_table.public.id
  subnet_id      = aws_subnet.public.id
}
