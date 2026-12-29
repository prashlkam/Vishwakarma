# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

output "instance_ids" {
  description = "IDs of the web servers."
  value       = google_compute_instance.web[*].id
}

output "bucket_url" {
  description = "Address of the assets bucket."
  value       = google_storage_bucket.assets.url
}
