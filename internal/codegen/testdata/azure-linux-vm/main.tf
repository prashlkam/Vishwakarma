# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "azurerm_resource_group" "main" {
  location = var.location
  name     = "${local.prefix}-rg"
  tags     = local.tags
}
