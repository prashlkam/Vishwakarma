# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "azurerm_linux_virtual_machine" "app" {
  admin_username        = "azureuser"
  location              = azurerm_resource_group.main.location
  name                  = "${local.prefix}-vm"
  network_interface_ids = [azurerm_network_interface.app.id]
  resource_group_name   = azurerm_resource_group.main.name
  size                  = var.vm_size
  tags                  = local.tags

  admin_ssh_key {
    public_key = var.ssh_public_key
    username   = "azureuser"
  }

  os_disk {
    caching              = "ReadWrite"
    storage_account_type = "StandardSSD_LRS"
  }

  source_image_reference {
    offer     = "ubuntu-24_04-lts"
    publisher = "Canonical"
    sku       = "server"
    version   = "latest"
  }

  lifecycle {
    ignore_changes = [source_image_reference]
  }
}
