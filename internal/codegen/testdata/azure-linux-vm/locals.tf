# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

locals {
  prefix = "${var.project_name}-app"
  tags = {
    project = var.project_name
  }
}
