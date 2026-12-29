# Generated with Vishwakarma. This is ordinary Terraform — edit it freely.

resource "google_compute_network" "main" {
  auto_create_subnetworks = false
  name                    = "${var.service_name}-net"
}

resource "google_compute_firewall" "web" {
  name          = "${var.service_name}-web"
  network       = google_compute_network.main.name
  source_ranges = ["0.0.0.0/0"]
  target_tags   = ["web"]

  allow {
    ports    = ["80", "443"]
    protocol = "tcp"
  }
}

resource "google_compute_subnetwork" "app" {
  ip_cidr_range            = "10.10.0.0/24"
  name                     = "${var.service_name}-app"
  network                  = google_compute_network.main.id
  private_ip_google_access = true
  region                   = var.region
}
