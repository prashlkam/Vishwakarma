# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

module "backup" {
  source = "./modules/bucket"
  name   = "${var.name}-backup"
  providers = {
    aws = aws.replica
  }
}

module "logs" {
  source = "./modules/bucket"
  name   = "${var.name}-logs"
}

module "service" {
  source                   = "./modules/service"
  client_security_group_id = aws_security_group.clients.id
  log_bucket               = module.logs.name
  name                     = var.name
  ports                    = [80, 443]
  subnet_ids               = module.vpc.private_subnets
  vpc_id                   = module.vpc.vpc_id
}
