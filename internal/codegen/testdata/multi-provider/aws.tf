# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

data "aws_region" "replica" {
  provider = aws.replica
}

resource "aws_s3_bucket" "primary" {
  bucket = "${var.name}-${random_id.suffix.hex}"
}

resource "aws_s3_bucket" "replica" {
  provider = aws.replica
  bucket   = "${var.name}-replica-${random_id.suffix.hex}"
}

resource "aws_s3_bucket_versioning" "primary" {
  bucket = aws_s3_bucket.primary.id

  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_versioning" "replica" {
  provider = aws.replica
  bucket   = aws_s3_bucket.replica.id

  versioning_configuration {
    status = "Enabled"
  }
}
