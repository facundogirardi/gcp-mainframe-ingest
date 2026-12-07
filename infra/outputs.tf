output "landing_bucket" {
  description = "Bucket donde se suben los archivos (incoming/<layout>/<archivo>)"
  value       = google_storage_bucket.landing.name
}

output "service_url" {
  value = google_cloud_run_v2_service.ingest.uri
}

output "image_repository" {
  value = "${var.region}-docker.pkg.dev/${var.project_id}/${google_artifact_registry_repository.images.repository_id}"
}

output "wif_provider" {
  description = "Valor para la variable GCP_WIF_PROVIDER del repositorio de GitHub"
  value       = google_iam_workload_identity_pool_provider.github.name
}

output "deployer_service_account" {
  description = "Valor para la variable GCP_DEPLOYER_SA del repositorio de GitHub"
  value       = google_service_account.deployer.email
}
