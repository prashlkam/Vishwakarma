# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "google_storage_bucket" "assets" {
  location                    = "EU"
  name                        = "${var.project_id}-${var.service_name}-assets"
  uniform_bucket_level_access = true

  versioning {
    enabled = true
  }
}

resource "google_storage_bucket_iam_member" "web" {
  bucket = google_storage_bucket.assets.name
  member = "serviceAccount:${google_service_account.web.email}"
  role   = "roles/storage.objectViewer"
}
