# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "aws_s3_bucket" "assets" {
  bucket = "${var.environment}-assets"
  tags   = merge(local.common_tags, { Name = "assets" })
}

resource "aws_s3_bucket_versioning" "assets" {
  bucket = aws_s3_bucket.assets.id

  versioning_configuration {
    status = "Enabled"
  }
}
