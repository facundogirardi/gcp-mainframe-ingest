variable "project_id" {
  description = "ID del proyecto de GCP"
  type        = string
}

variable "region" {
  description = "Región de los recursos"
  type        = string
  default     = "us-central1" # región de nivel 1: aplica la capa gratuita de Cloud Run
}

variable "image" {
  description = "Imagen inicial del servicio; después la actualiza el CI/CD"
  type        = string
  default     = "us-docker.pkg.dev/cloudrun/container/hello"
}

variable "max_instances" {
  description = "Máximo de instancias de Cloud Run"
  type        = number
  default     = 5
}

variable "processed_retention_days" {
  description = "Días que se conservan los archivos ya procesados"
  type        = number
  default     = 90
}

variable "deletion_protection" {
  description = "Protege la tabla de BigQuery contra borrado"
  type        = bool
  default     = true
}

variable "github_repo" {
  description = "Repositorio autorizado a desplegar (owner/repo) vía Workload Identity Federation"
  type        = string
  default     = "facundogirardi/gcp-mainframe-ingest"
}

variable "wif_pool_id" {
  description = "ID del pool de Workload Identity Federation (propio, para convivir con otros pools del proyecto)"
  type        = string
  default     = "mainframe-ingest-github"
}
