# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

data "google_compute_zones" "available" {
  region = var.region
}

resource "google_service_account" "web" {
  account_id   = var.service_name
  display_name = "Web servers"
}

resource "google_compute_instance" "web" {
  count = var.instance_count
  labels = {
    service = var.service_name
  }
  machine_type = var.machine_type
  name         = "${var.service_name}-${count.index}"
  tags         = ["web"]
  zone         = data.google_compute_zones.available.names[count.index]
  depends_on   = [google_compute_firewall.web]

  boot_disk {
    initialize_params {
      image = "debian-cloud/debian-12"
      size  = 20
    }
  }

  network_interface {
    subnetwork = google_compute_subnetwork.app.id
  }

  service_account {
    email  = google_service_account.web.email
    scopes = ["cloud-platform"]
  }
}
