# gcp-mainframe-ingest

[![CI](https://github.com/facundogirardi/gcp-mainframe-ingest/actions/workflows/ci.yml/badge.svg)](https://github.com/facundogirardi/gcp-mainframe-ingest/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)
![Terraform](https://img.shields.io/badge/IaC-Terraform-7B42BC?logo=terraform&logoColor=white)
![GCP](https://img.shields.io/badge/Google_Cloud-Cloud_Run_·_Eventarc_·_BigQuery-4285F4?logo=googlecloud&logoColor=white)

Pipeline **serverless y orientado a eventos** en Google Cloud para cargar en **BigQuery** los archivos de **ancho fijo** que genera el mainframe (salidas de procesos batch COBOL/Natural).

Se sube un archivo al bucket y en segundos los datos quedan consultables en BigQuery, sin servidores que administrar y con costo cero cuando no llegan archivos.

## Objetivo

- Llevar las salidas batch del mainframe (archivos de **ancho fijo**) a **BigQuery** de forma automática, sin servidores que administrar.
- Mostrar una arquitectura serverless y orientada a eventos (Cloud Storage → Eventarc → Cloud Run → BigQuery), con toda la infraestructura en **Terraform**.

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

Todo se hace desde [Cloud Shell](https://shell.cloud.google.com), que ya trae
`gcloud` y `gh`. Requisito: un proyecto de GCP con facturación vinculada.

Si Cloud Shell no tiene Terraform, instalalo en tu carpeta personal (queda guardado entre sesiones):

```bash
mkdir -p ~/bin && cd /tmp \
  && curl -fsSLo tf.zip https://releases.hashicorp.com/terraform/1.9.8/terraform_1.9.8_linux_amd64.zip \
  && unzip -o tf.zip terraform -d ~/bin && export PATH=$HOME/bin:$PATH && cd -
```

**1. Crear la infraestructura con Terraform (una sola vez):**

```bash
gh repo clone facundogirardi/gcp-mainframe-ingest && cd gcp-mainframe-ingest/infra
gcloud config set project MI-PROJECT-ID
terraform init
terraform apply -var project_id=MI-PROJECT-ID      # revisar el plan y confirmar con "yes"
```

Terraform crea:

- las APIs;
- el bucket, con limpieza automática de `processed/`;
- Artifact Registry;
- el dataset y la tabla de BigQuery;
- las cuentas de servicio con mínimo privilegio;
- el servicio de Cloud Run, que arranca con una imagen de ejemplo;
- el trigger de Eventarc;
- su propio pool de Workload Identity Federation, para convivir con otros pools del proyecto.

La región por defecto es `us-central1`, donde aplica la capa gratuita de Cloud Run.

> Si el `apply` falla con un error de Eventarc o de permisos del *service agent*, es porque las APIs recién
> habilitadas todavía se están propagando. Esperá un minuto y volvé a correr `terraform apply`.

**2. Conectar GitHub.** Cargá en el repo los valores que muestra `terraform output`, como *variables* de
Actions:

```bash
gh variable set GCP_PROJECT_ID   -b "MI-PROJECT-ID"
gh variable set GCP_REGION       -b "us-central1"
gh variable set GCP_WIF_PROVIDER -b "$(terraform output -raw wif_provider)"
gh variable set GCP_DEPLOYER_SA  -b "$(terraform output -raw deployer_service_account)"
```

**3. Desplegar.** Corré `gh workflow run deploy.yml`, o en GitHub andá a **Actions** → **Deploy** → **Run
workflow**. A partir de ahí, cada push a `main` que pasa la CI se despliega solo. El workflow construye la
imagen, la sube a Artifact Registry y actualiza Cloud Run.

**4. Probarlo de punta a punta:**

```bash
cd ..
BUCKET=$(terraform -chdir=infra output -raw landing_bucket)
gcloud storage cp samples/MOV20261130.txt gs://$BUCKET/incoming/movimientos/
sleep 20
bq query --nouse_legacy_sql 'SELECT canal, COUNT(*) n, SUM(importe) total FROM core.movimientos GROUP BY canal'
gcloud storage ls -r gs://$BUCKET/processed/
```

El servicio de Cloud Run es **interno**: no tiene URL pública y solo lo invoca Eventarc. Los logs de cada
archivo se ven en la consola, en ☰ → Cloud Run → `mainframe-ingest` → **Logs**.

**Costo:** con archivos de prueba, todo entra en las capas gratuitas de Cloud Run, Cloud Storage, BigQuery y
Eventarc. Para dar de baja todo, primero hay que quitar la protección de la tabla y después destruir:

```bash
terraform -chdir=infra apply -var project_id=MI-PROJECT-ID -var deletion_protection=false
terraform -chdir=infra destroy -var project_id=MI-PROJECT-ID -var deletion_protection=false
```

El bucket se borra solo si está vacío.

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

## Flujo de trabajo con Git

- `main` es la rama estable: siempre compila y pasa los tests.
- Cada cambio se hace en una rama corta que sale de `main`, con un prefijo según el tipo: `feat/`, `fix/`, `docs/` o `chore/`.
- Los commits son chicos y describen qué cambia y por qué (por ejemplo, `fix: redondeo de importes negativos`).
- Se abre un Pull Request contra `main`. GitHub Actions corre `gofmt`, `go vet`, los tests con `-race`, el build de la imagen y `terraform fmt` + `terraform validate`. Se mergea solo con el CI en verde.

```bash
git switch main && git pull
git switch -c feat/mi-cambio
# cambios + tests; antes de subir, lo mismo que corre el CI:
gofmt -l . && go vet ./... && go test -race ./...
cd infra && terraform fmt -check && terraform validate
git add -A && git commit -m "feat: descripción del cambio"
git push -u origin feat/mi-cambio
gh pr create --fill
```

Cuando el CI de `main` termina en verde, el workflow `deploy` construye la imagen y la publica en **Cloud Run** (servicio `mainframe-ingest`) sin pasos manuales. También se puede lanzar a mano desde *Actions → deploy → Run workflow*. Para volver atrás, se revierte el commit (`git revert`) y el pipeline despliega la versión anterior.

## Licencia

MIT

<!-- portfolio:start -->
---

### Más proyectos

Este repo forma parte de mi portfolio de **Go, Cloud (GCP), Python e IA aplicada a la modernización mainframe**.

| Proyecto | Qué hace | Stack |
|---|---|---|
| [legacy2go-ai](https://github.com/facundogirardi/legacy2go-ai) | Traduce Natural, COBOL y JCL a Go idiomático usando Claude | Go · IA |
| [mainframe-mcp](https://github.com/facundogirardi/mainframe-mcp) | Servidor MCP para que agentes de IA analicen JCL de z/OS | Python · MCP |
| [recordlayout-web](https://github.com/facundogirardi/recordlayout-web) | Diseños de registro COBOL/Natural en la web ([demo](https://recordlayout-web-copognmqpa-uc.a.run.app/#ejemplo=MOVIM.cbl)) | Go · TypeScript · Cloud Run |
| [recordlayout](https://github.com/facundogirardi/recordlayout) | CLI de diseños de registro a JSON/CSV con totales | Go |
| [go-scraper](https://github.com/facundogirardi/go-scraper) | Crawler concurrente con CLI y versión web en tiempo real ([demo](https://go-scraper-web-copognmqpa-uc.a.run.app)) | Go · TypeScript · Cloud Run |
| [mfconv](https://github.com/facundogirardi/mfconv) | Conversor de archivos mainframe (EBCDIC, COMP-3) a CSV/JSONL | Rust |
| [go-para-natural](https://github.com/facundogirardi/go-para-natural) | Curso de Go para programadores Natural/ADABAS | Go |

[Perfil de GitHub](https://github.com/facundogirardi) · [CV](https://storage.googleapis.com/cv-facundo-2026/CV-Facundo-Girardi.pdf) · [LinkedIn](https://www.linkedin.com/in/facundo-girardi/)
<!-- portfolio:end -->
