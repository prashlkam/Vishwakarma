# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

# From the public registry, so its version is pinned.
module "vpc" {
  source          = "terraform-aws-modules/vpc/aws"
  version         = "~> 5.0"
  azs             = ["eu-west-1a", "eu-west-1b"]
  cidr            = "10.0.0.0/16"
  name            = var.name
  private_subnets = ["10.0.1.0/24", "10.0.2.0/24"]
}

resource "aws_security_group" "clients" {
  name   = "${var.name}-clients"
  vpc_id = module.vpc.vpc_id
}
