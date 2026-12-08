terraform {
  required_version = ">= 1.6"
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.0"
    }
  }
  # backend "gcs" { bucket = "mi-proyecto-tfstate" prefix = "mainframe-ingest" }
}

provider "google" {
  project = var.project_id
  region  = var.region
}

locals {
  services = [
    "run.googleapis.com",
    "eventarc.googleapis.com",
    "pubsub.googleapis.com",
    "storage.googleapis.com",
    "bigquery.googleapis.com",
    "artifactregistry.googleapis.com",
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "sts.googleapis.com",
  ]
}

resource "google_project_service" "apis" {
  for_each           = toset(local.services)
  service            = each.value
  disable_on_destroy = false
}

# ---------------------------------------------------------------------------
# Almacenamiento: bucket de aterrizaje y repositorio de imágenes
# ---------------------------------------------------------------------------

resource "google_storage_bucket" "landing" {
  name                        = "${var.project_id}-mainframe-landing"
  location                    = upper(var.region)
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  force_destroy               = false

  # Los archivos ya cargados se borran a los N días.
  lifecycle_rule {
    condition {
      age            = var.processed_retention_days
      matches_prefix = ["processed/"]
    }
    action {
      type = "Delete"
    }
  }

  depends_on = [google_project_service.apis]
}

resource "google_artifact_registry_repository" "images" {
  repository_id = "mainframe-ingest"
  location      = var.region
  format        = "DOCKER"
  depends_on    = [google_project_service.apis]
}

# ---------------------------------------------------------------------------
# BigQuery
# ---------------------------------------------------------------------------

resource "google_bigquery_dataset" "core" {
  dataset_id  = "core"
  location    = var.region
  description = "Datos operativos cargados desde el mainframe"
  depends_on  = [google_project_service.apis]
}

resource "google_bigquery_table" "movimientos" {
  dataset_id          = google_bigquery_dataset.core.dataset_id
  table_id            = "movimientos"
  deletion_protection = var.deletion_protection

  time_partitioning {
    type  = "DAY"
    field = "fecha"
  }
  clustering = ["cuenta"]

  schema = jsonencode([
    { name = "cuenta", type = "STRING", mode = "REQUIRED" },
    { name = "fecha", type = "DATE", mode = "NULLABLE" },
    { name = "importe", type = "NUMERIC", mode = "NULLABLE", description = "PIC S9(11)V99" },
    { name = "cantidad", type = "INT64", mode = "NULLABLE" },
    { name = "canal", type = "STRING", mode = "NULLABLE" },
  ])
}

# ---------------------------------------------------------------------------
# Identidades (mínimo privilegio)
# ---------------------------------------------------------------------------

resource "google_service_account" "ingest" {
  account_id   = "mainframe-ingest"
  display_name = "Servicio de ingesta (Cloud Run)"
}

resource "google_service_account" "trigger" {
  account_id   = "mainframe-ingest-trigger"
  display_name = "Eventarc -> Cloud Run"
}

# La ingesta solo lee/mueve objetos de su bucket y escribe en su dataset.
resource "google_storage_bucket_iam_member" "ingest_objects" {
  bucket = google_storage_bucket.landing.name
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:${google_service_account.ingest.email}"
}

resource "google_bigquery_dataset_iam_member" "ingest_writer" {
  dataset_id = google_bigquery_dataset.core.dataset_id
  role       = "roles/bigquery.dataEditor"
  member     = "serviceAccount:${google_service_account.ingest.email}"
}

resource "google_project_iam_member" "trigger_receiver" {
  project = var.project_id
  role    = "roles/eventarc.eventReceiver"
  member  = "serviceAccount:${google_service_account.trigger.email}"
}

# El agente de Cloud Storage publica los eventos en Pub/Sub para Eventarc.
data "google_storage_project_service_account" "gcs" {}

resource "google_project_iam_member" "gcs_pubsub" {
  project = var.project_id
  role    = "roles/pubsub.publisher"
  member  = "serviceAccount:${data.google_storage_project_service_account.gcs.email_address}"
}

# ---------------------------------------------------------------------------
# Cloud Run + Eventarc
# ---------------------------------------------------------------------------

resource "google_cloud_run_v2_service" "ingest" {
  name                = "mainframe-ingest"
  location            = var.region
  ingress             = "INGRESS_TRAFFIC_INTERNAL_ONLY"
  deletion_protection = false

  template {
    service_account                  = google_service_account.ingest.email
    timeout                          = "900s"
    max_instance_request_concurrency = 4

    scaling {
      min_instance_count = 0
      max_instance_count = var.max_instances
    }

    containers {
      image = var.image
      env {
        name  = "GOOGLE_CLOUD_PROJECT"
        value = var.project_id
      }
      resources {
        limits = {
          cpu    = "1"
          memory = "512Mi"
        }
        cpu_idle = true
      }
      startup_probe {
        http_get {
          path = "/healthz"
        }
      }
    }
  }

  # La imagen la actualiza el pipeline de CI/CD (gcloud run deploy).
  lifecycle {
    ignore_changes = [template[0].containers[0].image, client, client_version]
  }

  depends_on = [google_project_service.apis]
}

resource "google_cloud_run_v2_service_iam_member" "trigger_invoker" {
  name     = google_cloud_run_v2_service.ingest.name
  location = var.region
  role     = "roles/run.invoker"
  member   = "serviceAccount:${google_service_account.trigger.email}"
}

resource "google_eventarc_trigger" "object_finalized" {
  name            = "mainframe-ingest-gcs"
  location        = var.region
  service_account = google_service_account.trigger.email

  matching_criteria {
    attribute = "type"
    value     = "google.cloud.storage.object.v1.finalized"
  }
  matching_criteria {
    attribute = "bucket"
    value     = google_storage_bucket.landing.name
  }

  destination {
    cloud_run_service {
      service = google_cloud_run_v2_service.ingest.name
      region  = var.region
      path    = "/"
    }
  }

  depends_on = [
    google_project_iam_member.gcs_pubsub,
    google_project_iam_member.trigger_receiver,
  ]
}
