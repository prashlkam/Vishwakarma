# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

output "replica_region" {
  description = "Region the replica is in."
  value       = data.aws_region.replica.name
}

output "archive_url" {
  description = "Address of the archive bucket."
  value       = google_storage_bucket.archive.url
}
