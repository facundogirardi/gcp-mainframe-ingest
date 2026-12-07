# gcp-mainframe-ingest

[![CI](https://github.com/facundogirardi/gcp-mainframe-ingest/actions/workflows/ci.yml/badge.svg)](https://github.com/facundogirardi/gcp-mainframe-ingest/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)
![Terraform](https://img.shields.io/badge/IaC-Terraform-7B42BC?logo=terraform&logoColor=white)
![GCP](https://img.shields.io/badge/Google_Cloud-Cloud_Run_·_Eventarc_·_BigQuery-4285F4?logo=googlecloud&logoColor=white)

Pipeline **serverless y orientado a eventos** en Google Cloud para cargar en **BigQuery** los archivos de **ancho fijo** que genera el mainframe (salidas de procesos batch COBOL/Natural).

Se sube un archivo al bucket y en segundos los datos quedan consultables en BigQuery, sin servidores que administrar y con costo cero cuando no llegan archivos.

## Arquitectura

```mermaid
flowchart LR
    MF[Mainframe<br/>batch nocturno] -->|FTP / gsutil| GCS[(Cloud Storage<br/>incoming/&lt;layout&gt;/)]
    GCS -->|object.finalized| EA[Eventarc]
    EA -->|CloudEvent| CR[Cloud Run<br/>servicio Go]
    CR -->|layout YAML| CR
    CR -->|streaming insert<br/>idempotente| BQ[(BigQuery<br/>particionado por fecha)]
    CR -->|OK| P[processed/AAAA/MM/DD/]
    CR -->|registros con error| R[rejected/*.tsv]
    CR -->|layout inexistente| F[failed/]
```

| Componente | Decisión |
|---|---|
| **Cloud Storage + Eventarc** | Procesamiento por evento, sin *polling*. El prefijo `incoming/<layout>/` elige el diseño de registro |
| **Cloud Run** | Escala a cero; ingress solo interno, porque únicamente lo invoca Eventarc con una cuenta de servicio propia |
| **Layouts en YAML** | Diseños de registro con posiciones 1-based como en el mainframe; tipos `string`, `int`, `decimal` (decimales implícitos, `PIC 9(n)V99`), `date` |
| **Importes** | `big.Rat` → `NUMERIC` de BigQuery. Nunca `float64` |
| **Idempotencia** | `insertId = objeto#línea`: si Eventarc reintenta, BigQuery descarta los duplicados |
| **Errores** | Registro inválido → `rejected/` con línea y motivo. Error permanente → `failed/` y `200` (no reintentar). Error transitorio → `500` (Eventarc reintenta con backoff) |
| **BigQuery** | Tabla particionada por `fecha` y *clusterizada* por `cuenta` para consultas baratas |
| **Seguridad** | Cuentas de servicio con mínimo privilegio a nivel bucket y dataset; deploy sin claves con **Workload Identity Federation**, restringido a la rama `main` de este repo |
| **Observabilidad** | Logs JSON con `severity` (formato de Cloud Logging) y el ID del CloudEvent |

## Ejemplo

Layout ([`layouts/movimientos.yaml`](layouts/movimientos.yaml)):

```yaml
name: movimientos
table: core.movimientos
record_length: 40
fields:
  - {name: cuenta,   start: 1,  length: 10, type: string, required: true}
  - {name: fecha,    start: 11, length: 8,  type: date}
  - {name: importe,  start: 19, length: 13, type: decimal, scale: 2}   # PIC S9(11)V99
  - {name: cantidad, start: 32, length: 5,  type: int}
  - {name: canal,    start: 37, length: 4,  type: string}
```

```bash
gcloud storage cp samples/MOV20261130.txt gs://$BUCKET/incoming/movimientos/
```

El archivo de muestra tiene 6 registros: 4 se cargan y 2 van a `rejected/movimientos/MOV20261130.txt.rechazos.tsv`:

```
4	cuenta: campo obligatorio vacío	          20261130000000001000000001WEB 
5	fecha="20261301": fecha inválida	000005555520261301000000050000000001ATM 
```

```sql
SELECT canal, COUNT(*) AS operaciones, SUM(importe) AS total
FROM core.movimientos
WHERE fecha = '2026-11-30'
GROUP BY canal;
```

## Despliegue

Requisitos: un proyecto de GCP con facturación, Terraform ≥ 1.6 y `gcloud`.

```bash
cd infra
cp terraform.tfvars.example terraform.tfvars   # completar project_id
terraform init
terraform apply
```

Terraform crea las APIs, el bucket (con limpieza automática de `processed/`), Artifact Registry, el dataset y la tabla de BigQuery, las cuentas de servicio, el servicio de Cloud Run, el trigger de Eventarc y la federación con GitHub.

Después, en el repositorio de GitHub, se cargan como *variables* los valores de `terraform output` (`GCP_PROJECT_ID`, `GCP_REGION`, `GCP_WIF_PROVIDER`, `GCP_DEPLOYER_SA`) y se ejecuta el workflow **Deploy**, que construye la imagen, la sube a Artifact Registry y la despliega.

## Desarrollo

```bash
go test ./...                 # layouts, procesador y endpoint, con fakes de GCS y BigQuery
cd infra && terraform fmt -check && terraform validate
```

```
cmd/ingest/          servicio HTTP para Cloud Run
internal/layout/     diseños de registro y conversión de tipos
internal/ingest/     orquestación: lectura, lotes, rechazos, movimiento de archivos
internal/gcp/        adaptadores de Cloud Storage y BigQuery
internal/server/     recepción de CloudEvents de Eventarc
infra/               Terraform
layouts/             diseños de registro
samples/             archivo de ejemplo
```

El CI corre `gofmt`, `go vet`, los tests con `-race`, el build de la imagen y `terraform fmt` + `terraform validate`.

## Licencia

MIT
