<!-- Español (Brasil) -->
# Contful

> 🏠 [Back to root](../README.md) &nbsp;|&nbsp; 🇨🇳 [简体中文](README_zh-CN.md) &nbsp;|&nbsp; 🇭🇰 [繁體中文](README_zh-TW.md) &nbsp;|&nbsp; 🇺🇸 [English](README_en.md) &nbsp;|&nbsp; 🇰🇷 [한국어](README_ko.md) &nbsp;|&nbsp; 🇯🇵 [日本語](README_ja.md) &nbsp;|&nbsp; 🇪🇸 [Español](README_es.md) &nbsp;|&nbsp; 🇧🇷 [Português](README_pt.md) &nbsp;|&nbsp; 🇷🇺 [Русский](README_ru.md) &nbsp;|&nbsp; 🇮🇷 [فارسی](README_fa.md)

Open source Headless CMS with multi-site management support.

## Características

- **Modelado de contenido**: modelos de contenido (colección / único) con 13 tipos de campo (texto, texto enriquecido, número, booleano, fecha, fecha-hora, email, URL, JSON, enumeración, **relación**, medios, contraseña); los campos admiten valor por defecto, validación, visualización condicional y orden por arrastrar y soltar
- **Relaciones**: los campos `relation` pueden referenciar entre modelos (único / múltiple); tanto REST como GraphQL expanden los resúmenes de las entradas referenciadas en una sola lectura (`?populate=`, 1 salto, hasta 5 campos), con consulta de referencias inversas y protección de borrado en cascada
- **Flujo de publicación**: máquina de estados borrador / publicado / archivado; las escrituras que cruzan el límite de «publicado» están sujetas al permiso `entry:publish`; se admiten publicación/despublicación programada y publicación/despublicación/borrado en lote
- **Biblioteca de medios**: árbol de carpetas, detección de dimensiones de imagen, 5 drivers de almacenamiento (Local / S3 / Aliyun OSS / Tencent COS / Huawei OBS)
- **Permisos**: roles RBAC con 10 grupos y 27 permisos granulares, metadatos de permisos mantenibles desde la UI, guardas a nivel de ruta en el frontend
- **Seguridad**: doble token JWT, contraseña de login cifrada asimétricamente con anti-replay de un solo uso, MFA (TOTP + códigos de recuperación), `crypto_mode` que alterna algoritmos internacionales (RSA/SHA-256/AES-256-GCM) y nacionales chinos (SM2/SM3/SM4-GCM), limitación de tasa en login, firma de integridad de datos
- **Capacidades abiertas**: Open API ofrece lectura de contenido REST (**solo lectura por ahora**) y **GraphQL** (esquema generado dinámicamente desde los modelos de contenido); API Tokens (emitidos por sitio, con caducidad, revocables/regenerables); Webhook (`content.*` 5 tipos de evento, firma HMAC, reintentos)
- **Multi-sitio**: gestiona varios sitios en una instancia; contenido / medios / tokens / auditoría aislados por sitio (`X-Site-ID`); locale y zona horaria por sitio
- **i18n**: consola en 9 idiomas (zh-CN / en-US / ja-JP / ko-KR / es-ES / pt-BR / ru-RU / fa-IR / fr-FR); las entradas llevan un marcador de locale
- **Operación**: centro de configuración del sistema (clave-valor + tipo + marca público/sistema), invalidación de caché por sitio / por modelo, estadísticas del panel, Admin `/health` + `/ready`

## Tech Stack

| Layer | Technology |
|-------|------------|
| Backend | Go 1.27 / Gin / GORM |
| Frontend | Vue 3.5 / TDesign / Vite 8 |
| Database | PostgreSQL 18 |
| Cache | Valkey 9 |

## Project Structure

```
contful/
├── admin/            # Admin API service (:9080)
├── openapi/          # Open API service (:8080)
├── console/          # Vue 3 console (:3000)
├── db/               # Database initialization scripts (init_pg.sql: DDL + seed data)
├── docker/           # Docker configuration (Dockerfile + docker-compose.yaml)
├── shell/            # Build scripts
├── build/            # Build artifacts (.gitignore)
├── logs/             # Log files (.gitignore)
└── uploads/          # User uploads (.gitignore)
```

## Quick Start

### Default Account

Log in to the admin dashboard with the following credentials after first deployment:

| Field | Value |
|-------|-------|
| Email | `admin@contful.com` |
| Password | `contful@com` |

> ⚠️ **Security Notice**: Please change your password immediately after first login.

### Prerequisites

- PostgreSQL 18
- Valkey 9+
- Go 1.27+
- Node.js 24+

### Method 1: Docker Deployment

```bash
# 1. Build images (execute in contful/ directory)
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-amd64-latest .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-amd64-latest .

# 2. Edit configuration files
#    - conf/console.yaml   # Console service config
#    - conf/openapi.yaml   # Open API service config
#    Default values are pre-configured; only update sensitive info like DB passwords

# 3. Start services
docker-compose -f docker/docker-compose.yaml up -d

# Access
#   Admin Dashboard:  http://localhost         (Console + Admin API)
#   Open API:        http://localhost:8080/   (direct)
```

> **Note**: Build commands are executed in the `contful/` directory with the current directory as the build context.

### Method 2: Local Development

```bash
# 1. Copy environment variable configuration
cp .env.example .env

# 2. Start database and cache (use remote or Docker local)
docker run -d --name contful-postgres -p 5432:5432 -e POSTGRES_PASSWORD=xxx postgres:18-alpine
docker run -d --name contful-redis -p 6379:6379 redis:7-alpine

# 2. Initialize database
psql -h <host> -U <user> -d contful -f db/init_pg.sql


# 3. Build
./shell/build.sh

# 4. Start services
./shell/dev.sh start

# Access
#   Admin Dashboard:  http://localhost:3000   (Console + Admin API :9080)
#   Open API:        http://localhost:8080/
```

### Method 3: Start Individually

```bash
# Build
./shell/build.sh console    # Build Console (Admin API + frontend)
./shell/build.sh openapi    # Build Open API

# Start a specific service
./shell/dev.sh logs admin   # View Admin API logs
./shell/dev.sh status       # Check service status
./shell/dev.sh stop         # Stop all services
```

## Script Reference

| Script | Purpose |
|--------|---------|
| `./shell/build-image.sh` | Build Docker images (for deployment) |
| `./shell/build.sh` | Local compilation (outputs to build/) |
| `./shell/dev.sh` | Local dev startup (compile + run) |

### Build Arguments

```bash
# PostgreSQL version (default)
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-amd64-latest .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-amd64-latest .


# ARM64 platform
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-arm64-latest --platform linux/arm64 .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-arm64-latest --platform linux/arm64 .
```

> **Note**: Build commands are executed in the `contful/` directory. When cross-compiling with `--platform`, `TARGETOS` and `TARGETARCH` are automatically configured.

## Service Reference

| Service | Port | Description |
|---------|------|-------------|
| Console | 3000 | Vue admin dashboard (dev mode) / 80 (Docker) |
| Admin API | 9080 | Admin dashboard API |
| Open API | 8080 | API de contenido (REST + GraphQL, **solo lectura por ahora**), escalable horizontalmente |

## Site Default Configuration

When a new site is created, the following default configuration is automatically written (stored in `contful_system_config` table):

| Config Key | Default Value | Description |
|------------|---------------|-------------|
| `storage.driver` | `local` | Storage driver: `local` / `oss` / `cos` / `obs` / `s3` |
| `storage.local.root` | `uploads` | Local storage root directory |
| `storage.local.base_url` | `/uploads` | Local storage access path |
| `integrity.enabled` | `false` | Enable data integrity signing (HMAC-SHA256) |
| `integrity.algorithm` | `HMAC-SHA256` | Signing algorithm |
| `integrity.signing_key` | _(empty) | Signing key, AES-256-GCM encrypted; auto-generated when `integrity.enabled=true` |

> **Tip**: Sensitive configs (`integrity.signing_key`, etc.) are encrypted via the `CONTFUL_CONFIG_MASTER_KEY` environment variable.
> For production, set a 32-byte random string as the master key:
> ```bash
> openssl rand -hex 32
> ```

## Documentation

- [Getting Started](https://contful.com/guide/quickstart)
- [Deployment Guide](https://contful.com/guide/deploy/)
- [Architecture Overview](https://contful.com/guide/architecture/overview)
- [Admin API Reference](https://contful.com/api/admin-api/overview)
- [Open API Reference](https://contful.com/api/open-api/overview)
- [Contributing Guide](https://contful.com/about/developers)
- [Release Notes](https://contful.com/guide/changelog)
