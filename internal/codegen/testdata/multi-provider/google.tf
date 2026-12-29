# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "google_storage_bucket" "archive" {
  location                    = "EU"
  name                        = "${var.name}-archive-${random_id.suffix.hex}"
  storage_class               = "ARCHIVE"
  uniform_bucket_level_access = true
}
