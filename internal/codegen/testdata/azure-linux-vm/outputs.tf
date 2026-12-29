# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

output "vm_id" {
  description = "ID of the virtual machine."
  value       = azurerm_linux_virtual_machine.app.id
}

output "private_ip" {
  description = "Private address of the virtual machine."
  value       = azurerm_network_interface.app.private_ip_address
}
