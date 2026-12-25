# 🐦 BlueBird

> Framework web liviano para **Go 1.25+** sobre `net/http`: HTML renderizado en el servidor con
> navegación SPA (View Transitions), ORM con genéricos, migraciones, validación, auth con sesiones
> cifradas y JWT, WebSocket, SSE, uploads, rate limit, caché, SEO, **apps de escritorio** y
> **deploy a VPS** con un CLI fuerte. Todo en **un solo binario**.

```bash
go install github.com/seip25/bluebird-go/cmd/bluebird@latest
bluebird new miapp && cd miapp && bluebird dev
```

Una landing + login + panel hecha con BlueBird pesa **~15–22 MB** (un binario con plantillas, JS,
CSS y migraciones embebidas) y usa aprox. **~20–60 MB de RAM**.En el VPS solo quedan el binario, `.env` y
`database/app.db`.

| Módulo | Para qué sirve | Import |
| --- | --- | --- |
| [App / Router / Ctx](#-rutas-handlers-y-ctx) | Rutas `GET /users/{id}`, grupos, middlewares, handlers que devuelven `error` | `bluebird` |
| [Render](#-vistas-html-render) | `html/template` con layouts automáticos, SEO, partials SPA, componentes UI | `bluebird/render` |
| [bluebird.js](#-bluebirdjs-el-cliente) | Navegación sin recargas, forms/acciones declarativos, toast, modal, DataTable… | `/_bb/bluebird.js` |
| [Validación](#-validación-y-bind) | `validate:"required,email"` + i18n + anti mass-assignment | `bluebird/validate` |
| [Base de datos](#-base-de-datos) | SQLite (WAL, pools lectura/escritura) por defecto; Postgres y MySQL | `bluebird/db` |
| [Modelos](#-modelos-orm) | ORM con genéricos: `model.Query[User](c).Where(…).All()` | `bluebird/model` |
| [Migraciones y seeds](#-migraciones-y-seeds) | Diff automático modelos ↔ base, `up`/`down`, lotes, seeds SQL y Go | `bluebird/migrate` |
| [Auth](#-autenticación) | Sesiones AES-256-GCM, JWT HS256, revocación, `Required`/`Guest`/`Role`/`Can` | `bluebird/auth` |
| OTP / 2FA | TOTP RFC 6238 (Google Authenticator), QR y códigos de recuperación | `bluebird/otp` |
| Mail | Envío SMTP (`starttls`/`ssl`/`none`), `log` y `memory` para reset de contraseña | `bluebird/mail` |
| Salud y métricas | `/healthz` y `/health/details` protegido (DB, memoria, goroutines, requests) | `bluebird` |
| Panel Admin | Panel `/admin` automático CRUD + DataTable para `model.Registered()` | `bluebird/admin` |
| [Hash](#-hash-de-contraseñas) | argon2id; verifica bcrypt y scrypt (migrar usuarios de Laravel/Node) | `bluebird/hash` |
| [CSRF](#-csrf) | `CrossOriginProtection` de Go 1.25 + token | `bluebird/csrf` |
| [Rate limit](#-rate-limit) | Ventana deslizante por IP real (detrás de nginx) o por usuario | `bluebird/ratelimit` |
| [Caché](#-caché-en-memoria) | Caché genérica con TTL, shards y `Remember` (singleflight) | `bluebird/cache` |
| [Uploads](#-subida-de-archivos) | MIME real, nombre UUID, `os.Root` contra path traversal | `bluebird/upload` |
| [WebSocket](#-websocket) | Hub con salas y auth + cliente con reconexión, cola y re-join | `bluebird/ws` |
| [SSE](#-server-sent-events) | Streams y broker por tópicos | `bluebird/sse` |
| [TableQuery](#-tablequery) | Búsqueda, filtros, orden y paginación desde la URL sin SQL injection | `bluebird/table` |
| [SEO](#-seo) | Meta, Open Graph, JSON-LD, `sitemap.xml`, `robots.txt` | `bluebird/seo` |
| [i18n](#-traducciones-i18n) | JSON por idioma, detección por `?lang=`/cookie/`Accept-Language` | `bluebird/i18n` |
| [Escritorio](#-aplicación-de-escritorio) | El binario abre una ventana (Edge/Chrome en modo app) | `bluebird/desktop` |
| [CLI](#-cli) | `new`, `make:*`, `dev`, `css`, `build`, `deploy` + comandos del binario | `cmd/bluebird` |
| [Deploy](#-despliegue-en-vps) | systemd + nginx/Caddy + Certbot, releases y rollback | `bluebird deploy:init` |

---

## Índice

1. [Instalación y primer proyecto](#-instalación-y-primer-proyecto)
2. [Estructura de un proyecto](#-estructura-de-un-proyecto)
3. [Arquitectura](#-arquitectura)
4. [Variables de entorno](#-variables-de-entorno)
5. [Rutas, handlers y Ctx](#-rutas-handlers-y-ctx)
6. [Respuestas y errores](#-respuestas-y-errores)
7. [Vistas HTML (render)](#-vistas-html-render)
8. [bluebird.js: el cliente](#-bluebirdjs-el-cliente)
9. [Validación y Bind](#-validación-y-bind)
10. [Base de datos](#-base-de-datos)
11. [Modelos (ORM)](#-modelos-orm)
12. [Migraciones y seeds](#-migraciones-y-seeds)
13. [Autenticación](#-autenticación)
14. [Hash de contraseñas](#-hash-de-contraseñas)
15. [CSRF](#-csrf)
16. [Rate limit](#-rate-limit)
17. [Caché en memoria](#-caché-en-memoria)
18. [Subida de archivos](#-subida-de-archivos)
19. [WebSocket](#-websocket)
20. [Server-Sent Events](#-server-sent-events)
21. [TableQuery](#-tablequery)
22. [SEO](#-seo)
23. [Traducciones (i18n)](#-traducciones-i18n)
24. [Middlewares](#-middlewares)
25. [Tareas periódicas y hooks](#-tareas-periódicas-y-hooks)
26. [CLI](#-cli)
27. [Aplicación de escritorio](#-aplicación-de-escritorio)
28. [React (modo híbrido)](#-react-modo-híbrido)
29. [Build y despliegue en VPS](#-despliegue-en-vps)
30. [Tests](#-tests)
31. [Seguridad por defecto](#-seguridad-por-defecto)
32. [Equivalencias con @seip/nextjs y Lila](#-equivalencias-con-seipnextjs-y-lila)
33. [Roadmap](#-roadmap)

---

## 🚀 Instalación y primer proyecto

Requisitos: **Go 1.25 o superior**. Nada más: SQLite es Go puro (`modernc.org/sqlite`, sin CGO) y
Tailwind se compila con el binario standalone (sin Node.js).

```bash
go install github.com/seip25/bluebird-go/cmd/bluebird@latest

bluebird new miapp            # crea el proyecto, descarga dependencias, migra la base
cd miapp
bluebird dev                  # http://localhost:8000 — recompila al cambiar .go, recarga el navegador
bluebird seed                 # crea admin@example.com / Admin12345 (solo fuera de producción)
```

El proyecto generado ya trae **landing, login, registro, logout, panel privado, API de usuarios
con DataTable, modo oscuro, i18n (es/en) y SEO**.

Opciones de `new`:

| Flag | Descripción |
| --- | --- |
| `--template web\|minimal\|api` | Preset del proyecto (`web` completo por defecto, `minimal` sin auth, `api` solo JSON) |
| `--module github.com/yo/miapp` | Ruta del módulo Go (por defecto el nombre) |
| `--title "Mi App"` | Nombre visible (`APP_TITLE`) |
| `--local ../bluebird-go` | Usa una copia local del framework (`replace` en `go.mod`) |
| `--no-install` | Solo copia archivos (sin `go mod tidy` ni base de datos) |

Generadores CLI disponibles: `make:auth`, `make:admin`, `make:component`, `make:layout`, `make:page`, `make:model`, `make:handler`, `make:middleware`, `make:crud`, `make:ui`, `make:migration`, `make:seed`.

Usar el framework sin el CLI:

```go
package main

import (
	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/render"
)

func main() {
	app := bluebird.New()
	app.Get("/", func(c *bluebird.Ctx) error {
		return c.Render("home", bluebird.M{"name": "Ana"}, render.Title("Inicio"))
	})
	app.Get("/api/ping", func(c *bluebird.Ctx) error { return c.JSON(bluebird.M{"pong": true}) })
	app.Run() // ./app serve | migrate | seed | desktop | routes | help
}
```

---

## 📁 Estructura de un proyecto

```
miapp/
├── main.go                     # //go:embed resources public database/... → binario autocontenido
├── app/
│   ├── app.go                  # bluebird.New(...) + rutas + SEO + seeds
│   ├── routes.go               # todas las rutas (marcador para make:crud)
│   ├── seeds.go                # seeds en Go
│   ├── handlers/               # home.go, auth.go, dashboard.go …
│   ├── models/                 # user.go … (se registran solos con init())
│   └── middleware/
├── resources/
│   ├── views/
│   │   ├── layouts/base.html   # layout (sobrescribe el del framework)
│   │   ├── pages/              # una página = solo su HTML
│   │   ├── components/         # parciales: {{ template "components/nav" . }}
│   │   └── errors/404.html     # opcional: páginas de error propias
│   ├── lang/es.json en.json
│   └── css/app.css             # entrada de Tailwind para `bluebird css build`
├── public/                     # se sirve en la raíz: /css/app.css, /favicon.svg, /js/app.js
├── database/
│   ├── migrations/             # <timestamp>_<nombre>.sql (embebidas)
│   ├── seeds/                  # *.sql (embebidos)
│   └── app.db                  # SQLite (no se versiona)
├── storage/                    # uploads, backups, certificados (no se versiona)
├── .env / .env.example
└── deploy/                     # generado por bluebird deploy:init
```

**Embebido vs. disco:** con `APP_DEBUG=true` y la carpeta `resources/` presente se leen los
archivos del disco (recarga en caliente). En producción se usa el `embed.FS`, así que el binario
funciona copiado a cualquier carpeta. `bluebird.WithDiskFS()` fuerza leer del disco siempre.

---

## 🏛 Arquitectura

### Decisiones

- **`net/http` de la librería estándar, no Gin.** Desde Go 1.22 el `ServeMux` tiene métodos y
  parámetros (`GET /users/{id}`), y Go 1.25 trae `http.CrossOriginProtection`. Los middlewares son
  `func(http.Handler) http.Handler`, compatibles con todo el ecosistema. La capa propia agrega lo
  que Gin aportaba (grupos, contexto con helpers, bind) y lo que Gin no tiene: **validación,
  modelos y migraciones que comparten la misma definición**.
- **Handlers que devuelven `error`**: `func(c *bluebird.Ctx) error`. El error va a un único
  manejador que responde JSON (APIs, `fetch`) o una página de error (navegador).
- **`Ctx` implementa `context.Context`**: se pasa directo a `db` y `model`
  (`model.All[User](c)`), y las transacciones viajan en el contexto.
- **Dependencias mínimas** (todo lo demás es stdlib):

| Dependencia | Uso |
| --- | --- |
| `modernc.org/sqlite` | SQLite en Go puro: compilación cruzada a Windows/macOS/Linux sin CGO |
| `golang.org/x/crypto` | argon2id, bcrypt, scrypt, `acme/autocert` (HTTPS automático) |
| `github.com/coder/websocket` | WebSocket chico y con `context` |
| Drivers opcionales | `pgx` / `go-sql-driver/mysql`: solo entran al binario si los importás |

### Paquetes

```
bluebird (raíz)   App, Router, Ctx, Bind, errores, serve (graceful, autocert), CLI del binario
├── config        .env (+ .env.local, .env.$APP_ENV) y accesos tipados
├── render        motor html/template: layouts, SEO, partials, helpers, dev reload
├── assets        embebe bluebird.js, tailwind.js y las vistas por defecto (/_bb/)
├── validate      reglas por struct tags, mensajes es/en/pt/fr
├── db            conexión, pools, transacciones en el contexto, paginación, dialectos
├── model         ORM con genéricos, relaciones, hooks, soft delete
├── migrate       diff modelos↔base, runner por lotes, seeds
├── auth · hash · csrf · ratelimit · cache · upload · ws · sse · table · seo · i18n
├── middleware    RequestID, Logger, Secure, CORS, Gzip, BodyLimit, Timeout, BasicAuth…
├── desktop       modo app de escritorio
├── netutil       IP real (TRUSTED_PROXIES), WantsJSON
└── cmd/bluebird  CLI de desarrollo (new, make:*, dev, css, build, deploy)
```

### Flujo de una request

```
Request
 → RequestID → Logger → Secure headers → Gzip → BodyLimit → CSRF → auth (sesión lazy) → i18n
 → ServeMux: ruta exacta | /_bb/* (assets framework) | /uploads/* | /healthz | fallback
     fallback: archivo de public/ → redirect de barra final → 404
 → middlewares del grupo / ruta → handler(c) error
 → error? → JSON {success:false,…} o página errors/<código>.html
```

---

## 🔧 Variables de entorno

Se cargan `.env`, `.env.local`, `.env.$APP_ENV` y `.env.$APP_ENV.local` (en ese orden de
prioridad creciente). **Las variables reales del sistema siempre ganan.** Soporta comillas,
`export`, comentarios, multilínea y `${OTRA:-default}`.

| Variable | Default | Descripción |
| --- | --- | --- |
| `APP_NAME` | `bluebird` | Nombre técnico (binario, carpeta de datos en escritorio) |
| `APP_TITLE` | `APP_NAME` | Nombre visible (títulos, `og:site_name`) |
| `APP_THEME` | `system` | Tema inicial antes de `localStorage` (`dark` · `light` · `system`) |
| `APP_CURRENCY` `NUMBER_FORMAT` | `$` `es` | Moneda y separadores numéricos (`es` `1.234,56` · `us` `1,234.56`) |
| `APP_ENV` | `production` | `development`, `testing`, `production`… |
| `APP_DEBUG` | `false` | Recarga en caliente, errores detallados, plantillas desde disco |
| `APP_URL` | — | URL pública (canonical, sitemap, cookies `Secure` si es https) |
| `APP_KEY` | — | **Obligatoria en producción** (32+ caracteres). `key:generate --write` |
| `APP_PREVIOUS_KEYS` | — | Claves anteriores, separadas por coma: siguen abriendo sesiones y secretos mientras rotás `APP_KEY` (`key:rotate`) |
| `APP_DESCRIPTION` `APP_KEYWORDS` `APP_AUTHOR` `OG_IMAGE` `APP_ICON` | — | Valores SEO por defecto |
| `TITLE_TEMPLATE` | `{title} - {project}` | Formato del `<title>` |
| `APP_TIMEZONE` | — | Zona para el helper `date` (ej. `America/Montevideo`) |
| `APP_DATA_DIR` | `.` | Carpeta escribible (base, uploads, logs). Escritorio la define sola |
| `LANG_DEFAULT` | `es` | Idioma por defecto |
| `HOST` / `PORT` | `127.0.0.1` / `8000` | Dónde escucha `serve` |
| `TRUSTED_PROXIES` | `0` | Proxies delante (nginx = 1, Cloudflare + nginx = 2) para la IP real |
| `READ_TIMEOUT` `WRITE_TIMEOUT` `SHUTDOWN_TIMEOUT` | `2m` `2m` `15s` | Timeouts del servidor |
| `MAX_BODY_SIZE` | `33554432` | Límite del body en bytes (32 MB) |
| `GZIP` | `true` | Compresión de HTML/CSS/JS/JSON |
| `CSP` | — | Content-Security-Policy opcional |
| `CORS_ORIGINS` | — | Orígenes para `middleware.CORS` |
| `LOG_LEVEL` `LOG_FORMAT` `LOG_FILE` | `info` `text` — | `debug/info/warn/error`, `json`, archivo de log |
| `DB_TYPE` | `sqlite` | `sqlite` · `postgres` (`pg`, `postgresql`) · `mysql` (`mariadb`) |
| `DB_FILE` | `database/app.db` | Archivo SQLite (relativo a `APP_DATA_DIR`) |
| `DATABASE_URL` | — | `postgres://…`, `mysql://…`, `sqlite://ruta?busy_timeout=5000&journal_mode=WAL&synchronous=NORMAL` |
| `DB_HOST` `DB_PORT` `DB_USER` `DB_PASSWORD` `DB_NAME` `DB_SSLMODE` | — | Alternativa a `DATABASE_URL` |
| `DB_MAX_OPEN` `DB_MAX_IDLE` | auto | Tamaño de los pools |
| `AUTO_MIGRATE` | `false` | Ejecuta migraciones pendientes al arrancar (siempre en escritorio) |
| `SESSION_COOKIE` `SESSION_TTL` | `bb_session` `7d` | Cookie de sesión y duración (`15m`, `12h`, `7d`, `2w`) |
| `JWT_SECRET` `JWT_TTL` | deriva de `APP_KEY` `1h` | Secreto propio para JWT (compartible con otros servicios) |
| `JWT_PREVIOUS_SECRETS` | — | Secretos JWT anteriores que todavía se aceptan |
| `LOGIN_URL` `HOME_URL` | `/login` `/dashboard` | Redirecciones de `auth.Required` / `auth.Guest` |
| `AUTH_REVOCATION` | `db` | `memory` para no persistir sesiones revocadas |
| `COOKIE_SECURE` | auto | Fuerza el flag `Secure` |
| `CSRF_EXEMPT` `CSRF_TRUSTED_ORIGINS` | — | Rutas sin CSRF (webhooks), por segmentos enteros, y orígenes confiables |
| `UPLOAD_DIR` `UPLOAD_URL` `UPLOAD_MAX_SIZE` | `storage/uploads` `/uploads` `10 MB` | Subidas |
| `TAILWIND_MODE` `TAILWIND_CSS` | `auto` `css/app.css` | `auto` · `build` · `play` (ver [Tailwind](#tailwind)) |
| `WS_ALLOWED_ORIGINS` | — | Orígenes extra para WebSocket |
| `TLS_AUTOCERT` `TLS_DOMAINS` `TLS_EMAIL` `TLS_CACHE_DIR` | — | HTTPS automático sin nginx |
| `TLS_CERT` `TLS_KEY` | — | HTTPS con certificados propios |
| `ROBOTS_BLOCK_NON_PROD` | `true` | Fuera de producción `robots.txt` bloquea todo |
| `DESKTOP_BROWSER` `DESKTOP_WIDTH` `DESKTOP_HEIGHT` `DESKTOP_ADDR` `DESKTOP_IDLE_EXIT` `DESKTOP_NO_IDLE_EXIT` `DESKTOP_TRAY` `DESKTOP_DATA_DIR` | — | Modo escritorio (ventana, escucha LAN, tray y keep-alive) |

```go
import "github.com/seip25/bluebird-go/config"

config.Get("API_URL", "http://localhost")   // string con default
config.Int("WORKERS", 4); config.Bool("FEATURE_X", false)
config.Duration("CACHE_TTL", time.Minute)   // "5m", "2d", "1w", "3600"
config.List("ALLOWED_IPS")                  // "a,b,c" → []string
config.Must("STRIPE_KEY")                   // panic con mensaje claro si falta
config.IsDebug(); config.IsProduction(); config.AppURL(); config.Path("storage", "x.txt")
config.Reset()                              // limpia config cargada y overrides (tests)
```

---

## 🧭 Rutas, handlers y Ctx

```go
app := bluebird.New(bluebird.WithFS(files))

app.Get("/", handlers.Home).Name("home")
app.Get("/posts/{slug}", handlers.ShowPost)             // c.Param("slug")
app.Get("/files/{path...}", handlers.Files)              // comodín final
app.Post("/contact", handlers.Contact, ratelimit.PerIP(3, time.Minute))
app.Page("/about", "about", render.Title("Nosotros"))    // ruta que solo renderiza

admin := app.Group("/admin", auth.Role("admin"))         // prefijo + middlewares
admin.Get("", handlers.AdminHome)                         // /admin
admin.Get("/users/{id}", handlers.AdminUser).Name("admin.user")

app.Use(middleware.CORS(middleware.CORSOptions{}))       // global (antes del primer request)
app.Mount("/legacy", otroHandler)                        // cualquier http.Handler
app.Static("/docs", os.DirFS("docs"))
app.WS("/ws", hub)

app.URL("admin.user", "id", 5)                           // "/admin/users/5"
```

- `Get` también responde `HEAD`. `Any` acepta cualquier método.
- `/` solo coincide con la home (se registra como `/{$}`); el resto cae al fallback.
- `/ruta/` redirige 301 a `/ruta` si existe.
- `bluebird routes` lista todo.

### API de `Ctx`

| Método | Descripción |
| --- | --- |
| `c.Param("id")` · `c.ParamInt("id")` | Parámetro de ruta (`ParamInt` → 400 si no es número) |
| `c.Query("q", "default")` · `c.QueryInt("page", 1)` · `c.QueryValues()` | Query string |
| `c.FormValue("x")` · `c.Header("X")` · `c.Cookie("x")` | Lectura |
| `c.SetHeader(k, v)` · `c.SetCookie(&http.Cookie{…})` | Escritura (cookies `HttpOnly`/`Lax` por defecto) |
| `c.IP()` | IP real según `TRUSTED_PROXIES` |
| `c.Bind(&v)` · `c.BindMap(&m)` · `c.RawBody()` · `bluebird.Bind[T](c)` · `c.Decode(&v)` | JSON / form / multipart / query + validación, mapas y cuerpo crudo |
| `c.Render("page", data, opts…)` | HTML con layout (`render.Title`, `render.Theme("dark")`, …) |
| `c.FormError("page", err, data)` | 422: JSON para fetch, o re-render del form con errores |
| `c.JSON(v)` · `c.OK(msg, data)` · `c.Fail(msg, code)` · `c.Invalid(err)` | JSON |
| `c.HTML(s)` · `c.Text(s)` · `c.Blob(ct, b)` · `c.NoContent()` | Otras respuestas |
| `c.File(path)` · `c.Attachment(path, name)` · `c.AttachmentBytes(name, ct, b)` | Archivos en disco o descarga de bytes en memoria |
| `c.Redirect(url)` · `c.Back("/")` | 302/303; para acciones de bluebird.js responde `{"redirect": url}` |
| `c.Status(201).JSON(v)` | Status para la siguiente respuesta |
| `c.User()` · `c.Login(identity)` · `c.Logout()` | Auth |
| `c.Lang()` · `c.T("clave", "name", x)` | i18n |
| `c.Upload("field", opts)` · `c.Uploads(…)` · `c.Files(…)` | Subidas |
| `c.SSE()` | Stream de Server-Sent Events |
| `c.Set/Get` · `c.IsPartial()` · `c.IsAction()` · `c.WantsJSON()` | Utilidades |
| `c.W` · `c.R` · `c.Context()` · `c.WithContext(ctx)` | Acceso a `net/http` |

Middlewares estándar en cualquier nivel:

```go
func Audit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slog.Info("audit", "user", auth.Current(r), "path", r.URL.Path)
		next.ServeHTTP(w, r)
	})
}
```

---

## ⚠️ Respuestas y errores

Devolvé un error desde el handler y BlueBird responde según el cliente:

```go
return bluebird.NotFound()                        // 404
return bluebird.Forbidden("Solo administradores")  // 403
return bluebird.BadRequest("Falta el id")          // 400
return bluebird.NewError(402, "Pago requerido")
return bluebird.Wrap(500, err, "No se pudo guardar") // se loguea err, se muestra el mensaje
return err // validate.Errors → 422 · model.ErrNotFound → 404 · upload.ErrTooLarge → 413 · otro → 500
           // valor repetido o registro relacionado → 409 · valor que la base rechaza → 400
```

| Cliente | Respuesta |
| --- | --- |
| `fetch`/bluebird.js, `/api/*`, `Accept: application/json` | `{"success": false, "message": "…", "errors": [{"field","rule","message"}]}` |
| Navegador | `resources/views/errors/<código>.html` → `errors/error.html` (incluido) |

Los `panic` se recuperan y responden 500 (con el detalle solo si `APP_DEBUG=true`). Para manejar
todo a tu manera: `app.ErrorHandler = func(c *bluebird.Ctx, err error) { … }`.

---

## 🖼 Vistas HTML (render)

### Páginas y layouts automáticos

Una página **solo contiene su HTML**. `c.Render` la envuelve en `layouts/base.html` y completa el
`<head>`:

```html
<!-- resources/views/pages/dashboard.html -->
{{/* layout: admin */}}                     ← opcional: otro layout (o "none")
<h1>{{ .T "dashboard.title" }}</h1>
{{ range .users }}<p>{{ .Name }} — {{ $.T "role" }}</p>{{ end }}

{{ define "head" }}<link rel="preload" href="/img/hero.webp" as="image" data-bb-head>{{ end }}
{{ define "scripts" }}<script src="{{ asset "js/chart.js" }}"></script>{{ end }}
```

```go
return c.Render("dashboard", bluebird.M{"users": users},
	render.Title("dashboard.title"),            // una clave i18n se traduce sola
	render.Description("Tu panel"),
	render.Canonical(""),                        // "" = APP_URL + ruta actual
	render.Image("img/og.png"),                  // og:image / twitter:image
	render.JSONLD(bluebird.M{"@context": "https://schema.org", "@type": "WebPage"}),
	render.Style("css/dashboard.css"), render.Script("js/chart.js"),
	render.NoIndex(),                            // <meta name="robots" content="noindex, nofollow">
	render.Layout("admin"), render.Status(201), render.BodyClass("bg-white"),
)
```

Opciones: `Title`, `Description`, `Keywords`, `Author`, `Image`, `Canonical`, `Robots`, `NoIndex`,
`OGType`, `JSONLD` (repetible, escapado seguro), `AddMeta(name, content)`, `Style`, `Script`,
`Head` (HTML confiable), `BodyClass`, `Layout`, `NoLayout`, `Status`, `ThemeColor`, `Icon`.

- Resolución: `pages/<nombre>.html` → `<nombre>.html`; extensiones `.html`, `.gohtml`, `.tmpl`.
- Un archivo que empieza con `<!DOCTYPE` o `<html>` se renderiza tal cual (sin layout).
- **Prioridad:** proyecto primero, framework después. Copiá y editá `layouts/base.html`,
  `errors/404.html` o cualquier componente para sobrescribirlo.
- Todo lo que no está en `pages/` ni `errors/` (layouts, components, partials) se carga como
  plantilla compartida: `{{ template "components/nav" . }}`.

El layout mínimo (el del framework) es:

```html
<!DOCTYPE html>
<html lang="{{ .Page.Lang }}">
<head>
  {{ template "bluebird/meta" . }}   <!-- title, description, OG, Twitter, canonical, JSON-LD, csrf-token -->
  {{ tailwind }}
  {{ block "head" . }}{{ end }}
</head>
<body data-layout="{{ .Layout }}">
  <main data-bb-outlet>{{ template "content" . }}{{ block "scripts" . }}{{ end }}</main>
  {{ bluebird }}
</body>
</html>
```

### Datos y métodos disponibles en las vistas

| En la plantilla | Qué es |
| --- | --- |
| `.users`, `.title`… | Lo que pasaste en `bluebird.M{}` |
| `.Page` | SEO: `.Page.Title`, `.Page.FullTitle`, `.Page.Description`, `.Page.URL`, `.Page.Lang`… |
| `.User` · `.Auth` | Identidad de la sesión (`nil` si es invitado) y si hay sesión |
| `.T "clave" "name" .x` | Traducción con reemplazos `{name}` |
| `.CSRF` · `.CSRFToken` | `<input type="hidden" name="_csrf">` y el token |
| `.Can "users.edit"` · `.HasRole "admin"` | Permisos y roles |
| `.Active "/dashboard*"` · `.ActiveClass "/" "font-bold"` | Link activo |
| `.Err "email"` · `.Old "email"` | Error de validación y valor anterior (formularios) |
| `.Query "q"` · `.URLWith "page" "2"` | Query actual y URL con cambios |
| `.Pagination .result` | Paginador HTML (mantiene la query string) |
| `.Lang` · `.Path` · `.Layout` · `.Debug` · `.Desktop` · `.AppName` · `.AppURL` · `.Request` | Contexto |

> Dentro de `{{ range }}` el punto cambia: usá `$` → `{{ $.T "clave" }}`.

### Funciones

`asset "css/app.css"` (URL con `?v=hash`, caché inmutable) · `style` · `script` · `bluebird` ·
`tailwind` · `json` (seguro dentro de `<script>`) · `jsonAttr` · `safe` · `safeURL` · `safeAttr` ·
`safeJS` · `dict "k" v …` · `list a b` · `add` `sub` `mul` `div` `mod` · `seq 5` · `upper` `lower`
`title` `trim` `replace` `split` `join` `truncate 80 .Text` `nl2br` `initials` · `contains`
`hasPrefix` `hasSuffix` · `default "—" .x` · `deref .Nota` (valor de un puntero, `""` si es nil) · `date "02/01/2006 15:04" .CreatedAt` (en
`APP_TIMEZONE`) · `formatNum .n` (`1.234` / `1.234,56`, decimales opcionales `formatNum .n 2`) ·
`formatMoney .total` (`$1.234,56`, respeta `APP_CURRENCY` y `NUMBER_FORMAT`) ·
`int` `int64` `float` · `numEq` `numNe` `numLt` `numLe` `numGt` `numGe` (comparación segura entre
`int`, `int64`, `float`…) · `now` · `config "APP_URL"` (nunca expone claves/secretos) · `appName` ·
`datatable` · `carousel`.

Tema inicial: configurá `APP_THEME=dark` en `.env` o `render.Theme("dark")` por vista para aplicar
la clase `.dark` en `<head>` antes del primer pintado si el usuario todavía no guardó `bb-theme`
en `localStorage`.

Funciones propias: `app.Views.AddFuncs(template.FuncMap{"precio": formatPrecio})`.

### Componentes `<x-...>` (UI Tailwind)

Incluidos en el framework y usables directamente como etiquetas `<x-...>` sin copiar nada (`bluebird make:ui` los copia a `resources/views/components/ui/` para editarlos).

**Reglas de sintaxis:**
- **Atributos literales e interpolación:** `variant="primary"` → string literal; `href="/users/{{ .ID }}/edit"` → interpolación automática; `:label='.T "auth.email"'`, `:value=".User.Email"` → expresión Go directa.
- **Booleanos:** atributo suelto `required` o `block` → `true`.
- **Slots:** el contenido entre `<x-card>...</x-card>` llega como `.slot`; los slots con nombre usan `<x-slot name="footer">...</x-slot>`.
- **Bucles (`<x-map>` / `<x-for>`):** `<x-map :items=".Users" as="u" index="i">...<x-empty>...</x-empty></x-map>` compila a `range` inline, así que `$u` e `$i` están disponibles en el cuerpo.
- **Componentes propios:** cualquier archivo en `resources/views/components/foo.html` se usa como `<x-foo />` (o explícitamente `<x-component.foo />`, y subcarpetas como `<x-component.admin.row />`).
- **Limitación de slots:** dentro de un slot (`<x-card>...</x-card>`), `.` es el dot del llamador, pero variables `$var` definidas afuera (como `$u` de un `range`) no están en alcance dentro del slot; pásalas como `:attr` (p. ej. `:user="$u"`).

```html
<x-form action="/login" toast="Bienvenido" redirect="/dashboard">
  <x-input name="email" type="email" label="Email" :value='.Old "email"' :error='.Err "email"' required />
  <x-button type="submit" variant="primary" size="md">Guardar</x-button>
</x-form>
<x-button href="/posts/new" variant="outline">Nuevo</x-button>
<x-label for="email" required>Correo electrónico</x-label>
<x-input name="email" type="email" label="Email" :value='.Old "email"' :error='.Err "email"' required />
<x-otp-input name="code" label="Código 2FA" :error='.Err "code"' required />
<x-textarea name="bio" label="Bio" :rows="5" :maxlength="500" />
<x-select name="role" label="Rol" :options='list "user" "admin"' :value=".role" />
<x-checkbox name="terms" label="Acepto los términos" />
<x-switch name="notify" label="Notificaciones" checked />
<x-card title="Pedidos" description="Últimos 30 días">
  <p>…</p>
  <x-slot name="footer"><x-button size="sm">Ver todo</x-button></x-slot>
</x-card>
<x-stat label="Ventas" value="$12.400" delta="+8%" trend="up" />
<x-alert tone="danger" title="Error" dismissible>{{ .message }}</x-alert>
<x-badge tone="success" dot>Pagado</x-badge>
<x-toast type="success" title="Listo">Cambios guardados.</x-toast>
<x-modal id="edit" title="Editar"><p>…</p></x-modal>   <button data-modal-target="#edit">
<x-drawer id="menu" side="left" title="Menú"><nav>…</nav></x-drawer>  <button data-drawer="#menu">
<x-dropdown id="acc" label="Cuenta" :items='list (dict "label" "Perfil" "href" "/me")' />
<x-tabs :tabs='list (dict "id" "a" "label" "A" "body" (safe "…") "active" true)' />
<x-pagination :page=".users" base="/users" />
<x-empty title="Sin pedidos" text="Aparecerán aquí" />
<x-spinner size="lg" /> · <x-theme-toggle /> · <x-avatar name="Ana Paz" />
```

Variantes de botón: `primary`, `secondary`, `outline`, `ghost`, `danger`, `success`; tamaños
`sm`, `md`, `lg`. Tonos: `info`, `success`, `warning`, `danger` (`primary`/`neutral` en badge).
Mensajes flash de un solo uso tras redirects clásicos: `c.Flash("Guardado", "success")` se muestra automáticamente como `<x-toast>` en el layout y en navegación SPA parcial.

### DataTable y Carousel desde Go

```html
<x-datatable :rows=".users" columns="id:ID,name:Nombre,email:Email,active:Activo:bool,created_at:Alta:datetime" />
<x-datatable columns="id,title" url="/api/posts" dataKey="data" :rowsPerPage="25"
             editUrl="/posts/{id}/edit" deleteUrl="/api/posts/{id}" />
<x-carousel :slides=".slides" :autoplay="5000" itemClass="basis-full md:basis-1/3" height="h-72" />
```

- Las filas pasan por `json.Marshal`, así que `json:"-"` y las claves sensibles (`password`,
  `token`, `hash`, `secret`) **nunca llegan al navegador**.
- Formatos de columna: `date`, `datetime`, `bool`, `money` (o una función global de JS). Las fechas
  ISO y los booleanos se formatean solos.
- `edit`/`delete` pueden ser nombres de funciones JS globales `(event, row) => {}`.
- Con `deleteUrl` pide confirmación, hace `DELETE` con CSRF y quita la fila.
- Escritorio: `<table>` con orden por columna; móvil: tarjetas. Búsqueda con debounce.

### Navegación SPA con partials

`bluebird.js` intercepta los links internos y pide la página con `X-BB-Partial: 1` y
`X-BB-Layout: <layout actual>`. Si el layout coincide, **el servidor renderiza solo la página**
(sin navbar ni footer: menos bytes y CPU) y el cliente reemplaza el contenido de
`[data-bb-outlet]` dentro de una **View Transition**. Si cambia el layout, llega la página
completa. Después de enviar formularios o acciones se pide la página completa para que el navbar
refleje login/logout.

Personalizá la animación en CSS:

```css
::view-transition-old(root), ::view-transition-new(root) { animation-duration: .2s; }
html[data-bb-loading] { cursor: progress; }   /* mientras carga */
```

### Tailwind

`{{ tailwind }}` decide qué cargar según `TAILWIND_MODE`:

| Modo | Comportamiento |
| --- | --- |
| `auto` (default) | En debug el runtime del navegador (`/_bb/tailwind.js`, clases al instante). En producción `public/css/app.css` si existe |
| `build` | Siempre el CSS compilado |
| `play` | Siempre el runtime del navegador |

`bluebird css build` (o `css watch`) descarga **una vez** el binario standalone de Tailwind v4
(sin Node.js), escanea tus vistas, `public/js` y las clases que usa el framework, y genera
`public/css/app.css` minificado. `bluebird build` lo hace automáticamente.

### Recarga en desarrollo

Con `APP_DEBUG=true` se inyecta un script SSE (`/_bb/dev-reload`): cambiar algo en
`resources/` o `public/` recarga el navegador, y cuando `bluebird dev` reinicia el binario por un
cambio en `.go` también.

---

## ⚡ bluebird.js: el cliente

Se sirve embebido en `/_bb/bluebird.js` (el layout lo incluye con `{{ bluebird }}`). Expone
`window.Bluebird` (alias `bluebird`), `bb()`, `Http()`, `BBDataTable`, `BBSocket`, `BBSSE`.

### Navegación

| Atributo / API | Efecto |
| --- | --- |
| Links internos | Navegación SPA + View Transition + prefetch al pasar el mouse |
| `data-no-router` · `rel="external"` · `target` · `download` | Navegación normal |
| `data-no-prefetch` | Sin prefetch |
| `data-partial-target="#panel"` (+ `data-push-url="true"` `data-transition="true"`) | Carga la página dentro de un elemento |
| `data-persist="true"` + `id` | El elemento conserva su estado entre páginas (reproductor, chat) |
| `<form method="get" data-navigate>` | Filtros/búsquedas como navegación SPA |
| `Bluebird.navigate(url, {replace, scroll, full})` · `Bluebird.reload()` | Programático |
| `Bluebird.onPageLoad(({url, initial}) => …)` | Código que debe correr en cada página |
| Eventos | `bb:page-load`, `bb:before-swap`, `bb:navigate`, `bb:partial-load` |
| `Bluebird.on/emit/off` · `Bluebird.store(k, v)` / `subscribe(k, fn)` | Bus de eventos y store global |
| `data-island="Nombre" data-props='{}'` + `window.__BB_MOUNT__` | Islas (React/Preact/Vue si las necesitás) |

Back/forward restauran el scroll; `#ancla` funciona; en `prefers-reduced-motion` no hay animación.

### Formularios y acciones (sin escribir JS)

```html
<form action="/register" method="post" data-bb-form data-toast="Cuenta creada" data-redirect="/dashboard">
  {{ .CSRF }}
  <x-input name="email" label="Email" required />
  <input name="password_confirmation" type="password" data-match="password" data-match-message="No coinciden">
  <div data-message hidden></div>
  <button type="submit" data-loading-text="Guardando…">Crear</button>
</form>

<button data-action="/api/posts/3" data-method="DELETE" data-confirm="¿Eliminar?" data-danger
        data-toast data-refresh="#posts-table">Eliminar</button>
```

Flujo: validación HTML5 → botones deshabilitados con spinner → `fetch` con CSRF → toast /
snackbar / `[data-message]` → errores por campo (422) junto a cada input (o en
`[data-error-for="campo"]`) → redirect / reset / refresh / callback. Si el servidor responde
`{"redirect": "/x"}` (lo hace `c.Redirect` en acciones) también navega.

| Atributo | Descripción |
| --- | --- |
| `data-bb-form` | Activa el envío AJAX (también lo activan `data-toast`, `data-snackbar`, `data-target`, `data-redirect`). `data-native` lo desactiva |
| `data-method="PUT"` | Método (los forms HTML solo soportan GET/POST) |
| `data-confirm="¿Seguro?"` (+ `data-danger`) | Diálogo de confirmación en links, botones y cualquier form, incluso los que no usan AJAX (`data-confirm-text` = detalle) |
| `data-toast[="Título"]` · `data-toast-error` · `data-snackbar` · `data-message="#sel"` | Feedback |
| `data-redirect="/x"` · `data-redirect-delay="800"` · `data-reload` | Después del éxito |
| `data-reset` / `data-reset="password,confirm"` | Limpia el form o algunos campos |
| `data-target="#el"` + `data-swap="inner|outer|append|prepend|text"` | Inserta `{"html": "…"}` o el HTML devuelto |
| `data-refresh="#tabla, #otro"` · `data-refresh="page"` | Recarga DataTables (`url`), elementos con `data-src` o la página |
| `data-callback="miFuncion"` | `miFuncion(data, el, result)` |
| `data-close-modal` | Cierra el `<dialog>` que contiene el form |
| `data-timeout="30000"` · `data-novalidate` · `data-unchecked="0"` | Varios |
| `data-action="/url"` + `data-method` + `data-body='{"x":1}'` + `data-include="#form"` | Acciones en cualquier elemento |

Eventos: `bb:request`, `bb:success`, `bb:error` (con `detail` = resultado).

### Utilidades declarativas

| Atributo | Efecto |
| --- | --- |
| `data-toggle="theme"` | Modo oscuro/claro (guardado en `localStorage`, sin parpadeo) |
| `data-toggle="command"` | Abre la paleta de comandos |
| `data-back` · `data-reload-page` | Volver atrás · recargar la página |
| `data-modal-target="#dialog"` · `data-close-modal` | `<dialog>` nativo (clic en el fondo cierra) |
| `data-drawer="#menu"` · `data-drawer-close` · `data-orientation="left|right|top|bottom"` | Drawer |
| `data-dropdown="#menu"` | Menú desplegable (cierra con clic afuera / Esc) |
| `data-tab-target="panel"` | Tabs (`.tabs > .tab-trigger + .tab-content`) |
| `data-toggle-hidden="#el"` · `data-toggle-class="a b" data-toggle-target="#el"` | Mostrar/ocultar, clases |
| `data-remove[="#el"]` | Quita un elemento (o el `[data-removable]` más cercano) |
| `data-password-toggle="#pass"` | Ver/ocultar contraseña |
| `data-copy="texto|#selector"` | Copiar al portapapeles |
| `data-scroll="#id"` | Scroll suave |
| `data-autosubmit[="400"]` | Envía el form al cambiar / al escribir |
| `data-char-count="#contador"` | Contador `n / maxlength` |
| `data-filter="#lista"` (+ `data-filter-item`, `data-filter-empty`) | Filtra una lista |
| `<time data-local-time datetime="…" data-format="date|time|datetime|relative">` | Fechas en la zona del usuario |
| `data-carousel` + `data-carousel-slide` (`-autoplay`, `-loop`, `-arrows`, `-indicators`) | Carrusel con scroll-snap, swipe y teclado |
| `a[data-command="Nombre"]` o `Bluebird.commands = [{label, href}]` | Paleta de comandos con **Ctrl/⌘ + K** |

### API JavaScript

```js
bb("toast", { title: "Guardado", description: "Listo", type: "success", position: "top-right", duration: 4000 });
bb("snackbar", { message: "Archivado", type: "info", action: { label: "Deshacer", onClick: undo } });
Bluebird.toast("Hola", "texto", "success"); Bluebird.snackbar("Copiado");
if (await Bluebird.confirm({ title: "¿Eliminar?", description: "No se puede deshacer", danger: true })) { … }
bb("modal", { id: "#edit" }); Bluebird.drawer("#menu", "open");

const users = await Http("/api/users");                       // GET con CSRF, JSON in/out
await Http("/api/users", "POST", { name: "Ana" });             // errores → throw (err.status, err.data)
await Http("/upload", "POST", false, new FormData(form));

Object.assign(Bluebird.messages.es, { confirm: "¿Seguro?" });   // textos propios: es, en, pt, fr según <html lang>

new BBDataTable("#tabla", { data, columns: [{ key: "name", title: "Nombre" }], rowsPerPage: 20,
  editUrl: "/users/{id}/edit", deleteUrl: "/api/users/{id}" });
```

### WebSocket y SSE en el navegador

```js
const socket = Bluebird.ws("/ws", { rooms: ["lobby"] });   // se cierra al salir de la página (persist: true para mantenerlo)
socket.on("chat", (data) => render(data));
socket.on("reconnecting", ({ attempt, delay }) => console.log("reconectando…", attempt));
socket.send("chat", { text: "hola" });   // se encola si está offline y se envía al reconectar
socket.join("room:42"); socket.leave("room:42");

const feed = Bluebird.sse("/events");
feed.on("notice", (d) => bb("toast", { title: d.message }));
```

```html
<div data-sse="/events" data-sse-event="notice" data-sse-swap="prepend" data-sse-toast="Aviso"></div>
```

`Http()` manda el token CSRF solo a este sitio. La navegación nunca inserta HTML de otro origen: si una
ruta redirige afuera, el navegador va a esa página, y los destinos `javascript:` se rechazan. Con
`middleware.CSPWithNonce()` funciona igual: solo corren los scripts que llevan el nonce de la respuesta
(`<script nonce="{{ .CSPNonce }}">`).

Reconexión con backoff exponencial + jitter (0,5 s → 15 s), heartbeat cada 25 s, reconexión
inmediata al volver online o a la pestaña, re-join de salas.

---

## ✔️ Validación y Bind

```go
type RegisterInput struct {
	Name     string `json:"name" validate:"trim,required,min=2,max=100" label:"Nombre"`
	Email    string `json:"email" validate:"trim,lower,required,email"`
	Age      int    `json:"age" validate:"min=18,max=120"`
	Role     string `json:"role" validate:"in=user|admin"`
	Password string `json:"password" validate:"required,password"`
	Confirm  string `json:"password_confirmation" validate:"required,match=Password"`
	Website  string `json:"website" validate:"url"`                       // vacío = se omite
	Code     string `json:"code" validate:"required,pattern=^[A-Z]{3}$"`  // pattern siempre al final
	Avatar   *multipart.FileHeader `form:"avatar"`
}

func Register(c *bluebird.Ctx) error {
	in, err := bluebird.Bind[RegisterInput](c) // JSON, x-www-form-urlencoded, multipart o query (GET)
	if err != nil {
		return c.FormError("register", err, bluebird.M{"Old": in}) // 422 JSON o re-render con .Err/.Old
	}
	…
}
```

- **Bind:** solo llena los campos del struct (anti mass-assignment). Los campos con `bind:"-"`
  (id, timestamps de `model.Base`, `role`…) **nunca se llenan desde el request**, tampoco dentro de structs, listas o mapas anidados.
  Convierte strings de formularios a `bool`, números y fechas (también cuando llegan como JSON
  desde bluebird.js). Nombre del campo: tag `json`, luego `form`, luego snake_case.
  Los textos llegan tal como se escribieron: usá `validate:"trim"` para quitar espacios (una
  contraseña puede empezar o terminar con uno). Las fechas sin zona se leen en `APP_TIMEZONE`.
- **Payloads dinámicos y webhooks:** `c.BindMap(&m)` (o `c.Decode(&m)` / `c.Bind(&m)` con
  `map[string]any` o `map[string]string`) acepta objetos JSON, formularios (omitirá `_csrf`) o query
  params sin declarar un struct. `c.RawBody()` lee y cachea el cuerpo crudo respetando
  `BodyLimit` y restaura `c.R.Body` para poder verificar firmas HMAC o recibir binarios (`gzip`)
  y seguir usando `Bind` después.

| Regla | Descripción |
| --- | --- |
| `required` | No vacío (strings sin espacios, slices con elementos, bool `true`) |
| `min=` `max=` `len=` | Largo (strings, en runas), cantidad (slices) o valor (números) |
| `gt=` `gte=` `lt=` `lte=` | Comparaciones numéricas |
| `email` `url` `uuid` `ip` `phone` `slug` | Formatos |
| `number` `numeric` `integer` `boolean` `date` `datetime` | Tipos en strings |
| `alpha` `alphanumeric` `alpha_dash` `alpha_space` | Caracteres (Unicode) |
| `in=a|b|c` `not_in=…` `equals=x` | Valores |
| `match=Campo` | Igual a otro campo (por nombre Go o JSON) |
| `password` / `password=10` | Mayúscula, minúscula, número y largo mínimo (8 por defecto) |
| `pattern=regex` / `regex=` | Expresión regular (al final del tag) |
| `trim` `lower` `upper` `xss` | Modificadores que cambian el valor antes de validar |

- Las reglas (salvo `required`) se omiten si el valor está vacío, **y `0` cuenta como vacío**: para
  exigir al menos 1 usá `required,min=1`.
- Structs anidados se validan solos (`address.city`), también dentro de listas y mapas
  (`items.0.price`). `dive` aplica las reglas que siguen a cada elemento de una lista:
  `Tags []string` con `validate:"max=5,dive,required,max=20"`.
- Mensajes en **es, en, pt, fr** según `c.Lang()`. `label:"Nombre"` cambia el nombre en el
  mensaje y `message:"…"` lo reemplaza entero.

```go
validate.Struct(&v, "es")                            // nil o validate.Errors
validate.SetMessage("es", "required", "Completá {field}")
validate.Register("cuit", func(v reflect.Value, param string, parent reflect.Value) bool {
	return len(v.String()) == 11
}, map[string]string{"es": "{field} no es un CUIT válido"})
errs := validate.New("email", "Ese email ya existe")  // error manual con el mismo formato
errs.Get("email"); errs.Has("email"); errs.Map(); errs.Messages()
```

---

## 🗄 Base de datos

SQLite por defecto, con lo que hace falta para producción:

- `journal_mode=WAL`, `busy_timeout=5000`, `synchronous=NORMAL`, `foreign_keys=ON`,
  `temp_store=MEMORY`, transacciones `IMMEDIATE`.
- **Dos pools:** escritura con **una** conexión y lectura con N (`query_only`). Es lo que elimina
  los `SQLITE_BUSY` bajo carga concurrente.
- Go puro: compila para cualquier plataforma sin CGO.

```go
import "github.com/seip25/bluebird-go/db"

rows, err := db.Query(c, "SELECT id, name FROM users WHERE role = ?", "admin") // []map[string]any
row, err := db.First(c, "SELECT * FROM users WHERE id = ?", id)                 // o db.ErrNotFound
var n int64
err = db.Value(c, &n, "SELECT COUNT(*) FROM users")
res, err := db.Exec(c, "UPDATE users SET active = ? WHERE id IN (?)", false, []int{1, 2, 3}) // IN expandido
res.RowsAffected; res.LastInsertID

page, err := db.Default().Paginate(c, 2, 20, 100, "SELECT * FROM orders WHERE user_id = ? ORDER BY id DESC", uid)
// page.Data, page.Total, page.Page, page.Limit, page.TotalPages
```

- Placeholders siempre con `?` (en Postgres se convierten a `$1, $2…`). Un slice como argumento
  expande `IN (?)`. Los `bool` se normalizan a `1/0` en SQLite/MySQL.
- `db.IsUniqueViolation(err)` detecta duplicados en los tres motores.
- **Backups online consistentes (SQLite WAL):** `db.Backup(ctx, destPath)` y
  `d.BackupTo(ctx, destPath)` ejecutan `VACUUM INTO` a un temporal seguido de `os.Rename` atómico
  para capturar todos los cambios pendientes del `-wal` en un único archivo listo para descargar o
  respaldar.
- `db.WithDB(ctx, d)` inyecta una conexión en el `context.Context` (usado por `TestApp` y casos
  multi-base).

### Transacciones

Todo lo que use el `ctx` del callback (`db.*` y `model.*`) corre en la transacción. Si devolvés
error o hay panic, `ROLLBACK`. Las anidadas usan `SAVEPOINT`.

```go
err := db.Tx(c, func(ctx context.Context) error {
	if err := model.Create(ctx, &order); err != nil {
		return err
	}
	res, err := db.Exec(ctx, "UPDATE stock SET qty = qty - ? WHERE product_id = ? AND qty >= ?", 1, pid, 1)
	if err == nil && res.RowsAffected == 0 {
		return errors.New("sin stock") // → ROLLBACK
	}
	return err
})
```

### PostgreSQL / MySQL / varias bases

```go
import _ "github.com/jackc/pgx/v5/stdlib"   // DB_TYPE=postgres  (driver "pgx")
import _ "github.com/go-sql-driver/mysql"    // DB_TYPE=mysql (agrega parseTime y utf8mb4)

analytics, err := db.Open(db.Config{Type: "sqlite", File: "database/analytics.db"})
model.Query[Event](c).On(analytics).All()
func (Event) Database() *db.DB { return analytics } // o fijo en el modelo
```

---

## 🧩 Modelos (ORM)

Un struct define **la tabla, el JSON, la validación y lo que acepta Bind**:

```go
package models

type User struct {
	model.Base                 // id (autoincrement), created_at, updated_at
	model.SoftDeletes          // deleted_at: Delete marca en vez de borrar (opcional)
	Name     string            `db:"name,size:150" json:"name" validate:"trim,required,min=2"`
	Email    string            `db:"email,unique" json:"email" validate:"trim,lower,required,email"`
	Password string            `db:"password,hidden,hash" json:"-" validate:"required,password"`
	Role     string            `db:"role,default:user,index" json:"role" bind:"-"`
	Settings map[string]any    `db:"settings,nullable" json:"settings"` // JSON automático
	TeamID   *int64            `db:"team_id,references:teams,ondelete:set_null" json:"team_id"`
	Posts    []Post            `json:"posts,omitempty"` // relación: no es columna
}

func init() { model.Register(&User{}) } // para make:migration
```

| Opción `db:"…"` | Efecto |
| --- | --- |
| `nombre` | Columna (por defecto snake_case del campo) |
| `pk` `auto` `uuid` | Clave primaria, autoincremental, UUID v4 generado al crear |
| `unique` `index` | Índice único / normal |
| `nullable` | Permite NULL (los punteros ya lo son) |
| `size:N` | `VARCHAR(N)` (por defecto 255) |
| `type:text` / `type:decimal(10,2)` | Tipo SQL explícito |
| `default:x` | Default en la tabla **y** aplicado en `Create` si el campo está vacío (`model.Create(c, &p, "active")` conserva el `false`/`0` de esas columnas: checkboxes sin marcar) |
| `hidden` | No se selecciona salvo `WithHidden()` |
| `hash` | Se hashea con argon2id al crear/actualizar (si no está hasheado) |
| `json` | Fuerza guardar como JSON (automático para map/slice/struct) |
| `references:tabla[.col]` `ondelete:cascade` `onupdate:…` | Clave foránea |
| `-` | Ignorar |

Tabla: `TableName() string` o el plural del tipo (`Category` → `categories`). `model.Base`
(int64), `model.UUIDBase` (string UUID), `model.SoftDeletes`. Tiempos en UTC.

### CRUD

```go
u := models.User{Name: "Ana", Email: "ana@x.com", Password: "Secreta123"}
err := model.Create(c, &u)                  // defaults, timestamps, hash, hooks; setea u.ID
u, err := model.Find[models.User](c, 1)     // o model.ErrNotFound (→ 404 si lo devolvés)
users, err := model.All[models.User](c)
u, err = model.First[models.User](c, map[string]any{"email": "ana@x.com"})
ok, err := model.Exists[models.User](c, map[string]any{"email": "ana@x.com"})
n, err := model.Count[models.User](c, map[string]any{"role": "admin"})

u.Name = "Ana María"
err = model.Save(c, &u)                      // todas las columnas (no pisa hidden vacíos)
err = model.Update(c, &u, "name", "email")   // solo esas (+ updated_at)
err = model.Delete(c, &u)                    // soft delete si tiene SoftDeletes
err = model.Restore(c, &u); err = model.ForceDelete(c, &u)
err = model.FirstOrCreate(c, map[string]any{"email": e}, &u)
err = model.UpdateOrCreate(c, map[string]any{"email": e}, &u)
```

### Consultas

```go
q := model.Query[models.User](c)
users, err := q.
	Where("age >= ? AND created_at > ?", 18, since).   // SQL tuyo: valores SIEMPRE como args
	OrWhere("role = ?", "admin").
	WhereEq("active", true).                           // columnas validadas
	WhereIn("id", []int64{1, 2, 3}).WhereNotIn("id", []int64{9}).
	WhereNull("deleted_at").WhereNotNull("email").WhereBetween("age", 18, 65).
	WhereMap(map[string]any{"role": "user", "team_id": nil}).  // nil → IS NULL, slice → IN
	WhereContains("name", "an").                       // LIKE escapado (ILIKE en Postgres)
	Search(term, "name", "email").                     // (name LIKE %t% OR email LIKE %t%)
	Order("created_at DESC, name").Latest().Limit(20).Offset(40).
	Select("id", "name").WithDeleted().OnlyDeleted().WithHidden().
	All()                                              // []User

u, err := q.First(); u, err = q.Find(id); n, err := q.Count(); ok, err := q.Exists()
page, err := q.Paginate(page, 20)                      // *db.Page[User] (limit máx. 100)
ids, err := q.Pluck("id")
n, err := model.Query[models.User](c).Where("last_login < ?", t).Update(map[string]any{"active": false})
n, err = model.Query[models.User](c).WhereEq("role", "guest").Delete() // o ForceDelete / Restore
sql, args := q.SQL()                                    // depurar
```

Protecciones: columnas validadas como identificadores, `Order` inválido devuelve error, y
**`Update`/`Delete` sin condiciones fallan** (`model.ErrNoConditions`).

### Relaciones (sin N+1)

```go
users, _ := model.All[models.User](c)
model.LoadMany(c, users, "user_id", func(u *models.User, posts []models.Post) { u.Posts = posts })

posts, _ := model.All[models.Post](c)
model.LoadOne(c, posts, "user_id", func(p *models.Post, u *models.User) { p.User = u })
```

### Hooks

```go
func (u *User) BeforeCreate(ctx context.Context) error { u.Email = strings.ToLower(u.Email); return nil }
// También: AfterCreate, BeforeUpdate, AfterUpdate, BeforeDelete, AfterDelete
```

---

## 🔁 Migraciones y seeds

```bash
bluebird make:migration              # compara app/models con la base y escribe el SQL
bluebird make:migration add_phone    # con nombre
bluebird migrate                     # aplica las pendientes (cada una en transacción, por lotes)
bluebird migrate:status              # aplicadas / pendientes / archivos faltantes
bluebird migrate:rollback --steps 1  # revierte el último lote (necesita sección Down)
bluebird migrate:fresh --seed        # borra todo y migra (pide --force en producción)
bluebird make:seed usuarios          # database/seeds/<fecha>_usuarios.sql
bluebird seed                        # seeds pendientes (con registro) · seed --force · seed nombre
```

> El CLI ejecuta estos comandos con `go run .`. En el servidor usá el binario:
> `./miapp migrate`.

El diff crea tablas (respetando el orden de las claves foráneas), agrega columnas e índices
nuevos y genera el `Down`. **Nunca borra columnas solo:** las deja comentadas para que decidas.
No compara cambios de tipo. Si hay migraciones pendientes, `make:migration` se niega (el diff
saldría duplicado).

```sql
-- Up
CREATE TABLE "posts" (
    "id" INTEGER PRIMARY KEY AUTOINCREMENT,
    "user_id" INTEGER NOT NULL REFERENCES "users"("id") ON DELETE CASCADE,
    "title" VARCHAR(200) NOT NULL
);
CREATE INDEX IF NOT EXISTS "idx_posts_user_id" ON "posts" ("user_id");

-- Down
DROP TABLE IF EXISTS "posts";
```

Migraciones y seeds en Go (se ordenan junto con los archivos):

```go
migrate.Register("20261112093000_backfill_slugs",
	func(ctx context.Context) error { _, err := db.Exec(ctx, "UPDATE posts SET slug = lower(title)"); return err },
	func(ctx context.Context) error { _, err := db.Exec(ctx, "UPDATE posts SET slug = NULL"); return err })

migrate.RegisterSeed("001_admin", func(ctx context.Context) error {
	return model.FirstOrCreate(ctx, map[string]any{"email": "admin@x.com"}, &models.User{Name: "Admin", Email: "admin@x.com", Password: "…"})
})
```

Historial en `_bluebird_migrations` y `_bluebird_seeds`. Los archivos van embebidos en el binario.
Con `AUTO_MIGRATE=true` (y siempre en escritorio) se aplican al arrancar. Si varios servidores
arrancan a la vez, uno migra y los demás esperan.

---

## 🔐 Autenticación

La sesión se guarda en una cookie `HttpOnly`, `SameSite=Lax` y `Secure` (si `APP_URL` es https),
**cifrada y autenticada con AES-256-GCM** (clave derivada de `APP_KEY`): el cliente no puede
leerla ni modificarla. Cada sesión tiene un id revocable.

```go
// Login
user, err := model.Query[models.User](c).WithHidden().WhereEq("email", in.Email).First()
if err != nil || !hash.Verify(in.Password, user.Password) {
	return c.FormError("login", validate.New("email", "Credenciales inválidas"), bluebird.M{"Old": in})
}
token, err := c.Login(auth.Identity{ID: user.ID, Name: user.Name, Email: user.Email, Role: user.Role,
	Permissions: []string{"posts.*"}}, auth.Options{TTL: 30 * 24 * time.Hour})
// Con checkbox "Recordarme" (false emite cookie de sesión que vence al cerrar el navegador):
token, err = c.Login(id, auth.WithRemember(in.Remember)) // o auth.Options{SessionOnly: true}
return c.Redirect("/dashboard")

// Logout: revoca la sesión en el servidor (aunque alguien conserve la cookie) y borra la cookie
c.Logout()

// Auto-login local para apps duales Web + Desktop (127.0.0.1 en desktop, OTP/login en LAN):
app.Use(desktop.AutoAuth(func(r *http.Request) (*auth.Identity, error) {
	return &auth.Identity{ID: 1, Name: "Equipo local", Role: "admin"}, nil
})) // envuelve auth.LoopbackMiddleware (ignora headers X-Forwarded-* por defecto)

// Usuario actual (handler, middleware o plantilla: .User / .Auth)
if u := c.User(); u != nil { u.ID; u.Role; u.HasRole("admin"); u.Can("posts.edit") }
```

### Proteger rutas

```go
app.Group("/dashboard", auth.Required())                     // invitados → /login?from=/dashboard ; /api → 401 JSON
app.Group("", auth.Guest()).Get("/login", LoginPage)          // logueados → /dashboard
app.Group("/admin", auth.Role("admin", "owner"))              // 403 si no tiene el rol
app.Get("/reports", Reports, auth.Can("reports.view"))        // permisos: "*", "reports.*", "reports.view"
auth.Required(auth.GuardOptions{Redirect: "/entrar"})
```

### API con JWT (apps móviles, scripts, otros servicios)

```go
token, err := auth.IssueToken(auth.Identity{ID: u.ID, Role: u.Role}, time.Hour) // HS256
return c.JSON(bluebird.M{"token": token})
// El cliente envía: Authorization: Bearer <token>   → c.User() funciona igual que con la cookie
```

Solo se acepta `HS256` (se rechaza `alg: none` y cualquier otro algoritmo), con verificación en
tiempo constante y `exp`/`nbf`. Las peticiones con `Bearer` y sin cookie de sesión no requieren
token CSRF. `auth.SignJWT(claims)` / `auth.ParseJWT(token)` para claims propios;
`JWT_SECRET` permite compartir el secreto con otros servicios.

### Revocación

`Logout`, `auth.Revoke(sid, exp)` y `auth.RevokeToken(token)` invalidan sesiones y JWT. Se guardan
en la tabla `_bluebird_revoked_sessions` (con copia en memoria) y sobreviven reinicios.
`auth.RevokeUser(id)` cierra **todas** las sesiones y JWT de un usuario (cambio de contraseña, cuenta
desactivada). `AUTH_REVOCATION=memory` o `auth.SetStore(miStore)` (por ejemplo Redis) para cambiarlo.

Con varios procesos sobre la misma base, los demás se enteran de un cierre de sesión en unos 10 segundos.

Los WebSocket y los SSE abiertos se cierran cuando termina la sesión (código 4401 en WebSocket). El panel
admin cierra las sesiones de una cuenta al cambiarle el rol, el email, la contraseña o desactivarla.

Un JWT firmado con un claim `use` propio (`"use": "download"`) no sirve para iniciar sesión.

### Cambiar `APP_KEY`

```bash
bluebird key:rotate      # clave nueva en .env; la anterior pasa a APP_PREVIOUS_KEYS (nadie pierde la sesión)
# reiniciá la app
bluebird key:reseal      # vuelve a cifrar los secretos 2FA con la clave nueva (o: key:reseal tabla.columna)
# pasado SESSION_TTL, vaciá APP_PREVIOUS_KEYS
```

`auth.Reseal(valor)` hace lo mismo con un valor cifrado con `auth.Encrypt`.

### Tokens con propósito, 2FA y redirecciones

```go
// Enlaces de un solo tipo: un token de "password-reset" no sirve como sesión ni como login pendiente
tok, err := auth.EncryptFor("password-reset", resetToken{…})
err = auth.DecryptFor("password-reset", tok, &t)

// 2FA: State guarda el secreto cifrado, el último código usado y los códigos de recuperación
st, recovery, ok, err := otp.Enroll(secret, in.Code)  // activar
next, ok, err := st.Check(in.Code)                    // verificar: guardá next (el código no se reutiliza)

hash.VerifyDummy(in.Password)                         // el email no existe: tarda lo mismo que Verify
c.Redirect(bluebird.LocalURL(c.Query("from"), "/dashboard")) // solo rutas de este sitio
```

> **`APP_KEY` es obligatoria en producción** (32+ caracteres): sin ella `Login` falla. En
> desarrollo se usa una clave temporal (las sesiones se pierden al reiniciar). Generala con
> `bluebird key:generate --write`.

---

## 🔑 Hash de contraseñas

```go
h, err := hash.Make("Secreta123")      // $argon2id$v=19$m=19456,t=2,p=1$… (parámetros OWASP)
ok := hash.Verify("Secreta123", h)     // tiempo constante
if ok && hash.NeedsRehash(h) { … }     // migra bcrypt/scrypt/parámetros viejos a argon2id
```

`Verify` también acepta **bcrypt** (`$2a$`, `$2b$`, `$2y$` de Laravel/PHP/Node) y el formato
**scrypt** de @seip/nextjs (`$scrypt$N=16384,r=8,p=1$salt$hash`), para migrar usuarios
existentes. Con `hash` en el tag del modelo no hace falta llamarlo a mano.

---

## 🛡 CSRF

Activado por defecto en dos capas:

1. **`http.CrossOriginProtection` (Go 1.25):** rechaza peticiones de otros sitios usando
   `Sec-Fetch-Site`/`Origin`.
2. **Token:** valor aleatorio en una cookie `HttpOnly` que debe volver en `X-CSRF-Token` o en el
   campo `_csrf`. Las plantillas lo tienen en `{{ .CSRF }}` y `<meta name="csrf-token">`;
   bluebird.js y `Http()` lo envían solos.

```go
app := bluebird.New(
	bluebird.WithCSRF(csrf.SkipPrefixes("/api/webhooks", "/api/nube/")),
	// o bluebird.WithCSRFExempt("/webhooks/"),
	// o csrf.Options{Skip: func(r *http.Request) bool { … }, TrustedOrigins: []string{"https://admin.midominio.com"}},
)
app.SkipCSRF("/webhooks_paypal") // también se puede agregar al registrar rutas
// o CSRF_EXEMPT=/webhooks/,/api/public/   CSRF_TRUSTED_ORIGINS=https://…
```

Las rutas exentas se comparan por segmentos enteros: `/webhooks` cubre `/webhooks/stripe` pero no
`/webhooks-admin`. Terminá la ruta en `*` para un prefijo de texto (`/webhooks*`).

Las peticiones API con `Authorization: Bearer <token>` y sin cookie de sesión activa saltan
automáticamente la validación CSRF.

---

## 🚦 Rate limit

```go
app.Post("/login", Login, ratelimit.PerIP(5, time.Minute))
app.Group("/api", ratelimit.PerIP(100, time.Minute))

lim := ratelimit.New(10, time.Hour)                // por usuario, por acción…
app.Post("/reports", Export, lim.Middleware(ratelimit.KeyFunc(func(r *http.Request) string {
	return "user:" + strconv.FormatInt(auth.Current(r).ID, 10)
}), ratelimit.Message("Máximo 10 exportaciones por hora")))

if res := lim.Allow("ip:" + c.IP()); !res.Allowed { … res.RetryAfter … }
lim.Reset(key) // por ejemplo, después de un login correcto
```

**Limitá también por cuenta** lo que verifica una contraseña o un código. Solo por IP no alcanza: con
muchas direcciones se sigue probando contra la misma cuenta.

```go
var loginAttempts = ratelimit.New(10, 15*time.Minute) // una sola instancia, fuera del handler

if err := c.Throttle(loginAttempts, in.Email); err != nil { // 429 con Retry-After
	return err
}
```

`make:auth` ya lo trae en login, 2FA y reset de contraseña, y el panel admin en su 2FA. La
contrapartida: quien conozca un email puede bloquear el login de esa cuenta hasta 15 minutos
(restablecer la contraseña lo desbloquea).

Con varios procesos o servidores, `Shared` lleva la cuenta en la base (tabla `bb_rate_limits`); si la
base falla, sigue en memoria:

```go
var loginAttempts = ratelimit.New(10, 15*time.Minute).Shared("login")
```

Ventana deslizante en memoria (por proceso). Responde 429 con `Retry-After` y `X-RateLimit-*`
(JSON para APIs). La IP sale de `TRUSTED_PROXIES`: con `0` (default) se usa la IP TCP y se
ignoran los headers (cualquiera puede falsificarlos); con nginx usá `1`. Las IPv6 se agrupan por
/64, que es lo que recibe un solo cliente.

---

## 🧠 Caché en memoria

```go
var products = cache.New[int64, Product](cache.Options{TTL: 5 * time.Minute, MaxEntries: 10_000})

p, err := products.Remember(id, 0, func() (Product, error) { return model.Find[Product](ctx, id) })
products.Set(id, p, time.Minute); products.Get(id); products.Delete(id); products.Clear()
products.DeleteFunc(func(k int64) bool { return k > 100 })

// Caché global string → any
stats, err := cache.Remember("home:stats", time.Minute, func() (Stats, error) { return loadStats(ctx) })
cache.Delete("home:stats")
```

Genérica, con 32 shards (`maphash.Comparable`), limpieza periódica y `Remember` con
**singleflight**: si 100 requests piden la misma clave a la vez, la función corre una sola vez.

---

## 📁 Subida de archivos

```go
file, err := c.Upload("avatar", upload.Options{Folder: "avatars", MaxSize: 2 << 20, Types: upload.Images})
if err != nil { return err } // ErrTooLarge → 413, ErrType/ErrFolder/ErrEmpty → 400
// file.URL = "/uploads/avatars/6f1c….webp", file.Path, file.Name, file.Original, file.Size, file.MIME

files, err := c.Uploads("docs", upload.Options{Folder: "docs", Types: upload.Documents})
upload.Delete(file.Path)
```

- El tipo se detecta **por el contenido** (no se confía en el cliente) y la extensión sale del MIME.
- Nombre aleatorio (UUID); `KeepOriginalName: true` usa un slug del nombre original + sufijo.
- HTML, SVG, JS y PHP se rechazan salvo `AllowDangerous: true`. Los XML (`.xml`, como CFE DGI) se
  rechazan por defecto y pueden habilitarse de forma aislada con `AllowXML: true` (y/o
  `Types: upload.XML`) **sin** permitir HTML/SVG/JS/PHP ni servirse inline.
- La escritura pasa por **`os.Root`**: path traversal imposible. Las carpetas solo aceptan `a-z0-9_-/`.
- Se sirven en `/uploads/` con `nosniff`, CSP `sandbox` y descarga forzada para lo que no es
  imagen/video/audio/PDF (incluyendo `.xml`).
- Conjuntos: `upload.Images`, `upload.Documents`, `upload.Media`, `upload.XML`, o `[]string{"image/*", "application/pdf"}`.

---

## 🔌 WebSocket

Corre **en el mismo binario** (sin un proceso aparte):

```go
hub := ws.NewHub(ws.Options{
	RequireAuth: true,                                         // 401 sin sesión
	CanJoin: func(c *ws.Conn, room string) bool { return strings.HasPrefix(room, "public:") },
})
hub.OnConnect(func(c *ws.Conn) { c.Join("lobby") })            // los usuarios entran solos a "user:<id>"
hub.On("chat", func(c *ws.Conn, m ws.Message) {
	var in struct{ Text string `json:"text"` }
	if m.Bind(&in) != nil { return }
	hub.Broadcast("lobby", "chat", bluebird.M{"from": c.User.Name, "text": in.Text})
})
hub.OnDisconnect(func(c *ws.Conn) { … })
app.WS("/ws", hub)

// Desde cualquier handler:
hub.ToUser(userID, "notification", bluebird.M{"text": "Nuevo pedido"})
hub.Broadcast("", "deploy", nil)                                // a todos
hub.Count("lobby")
hub.DisconnectUser(userID)                                      // cierra las conexiones de un usuario
```

Protocolo JSON `{"type", "data", "room"}`. Incluye `ping/pong`, `join/leave` autorizados por
`CanJoin`, verificación de `Origin` (mismo host + `WS_ALLOWED_ORIGINS`), límite de mensaje
(64 KB), ping del servidor cada 25 s, cola por conexión (clientes lentos se desconectan) y cierre
ordenado al apagar. Cliente: [`Bluebird.ws()`](#websocket-y-sse-en-el-navegador).

---

## 📡 Server-Sent Events

```go
broker := sse.NewBroker()
app.Get("/events", func(c *bluebird.Ctx) error { return broker.Serve(c.W, c.R, "news") })
broker.Publish("news", "notice", bluebird.M{"message": "Hola"})

// Stream manual
app.Get("/progress", func(c *bluebird.Ctx) error {
	s, err := c.SSE()
	if err != nil { return err }
	for i := 0; i <= 100; i += 10 {
		s.Send("progress", bluebird.M{"pct": i})
		time.Sleep(200 * time.Millisecond)
	}
	return nil
})
```

Keep-alive cada 25 s, `retry` configurado, `X-Accel-Buffering: no` para nginx y sin gzip.

---

## 📊 TableQuery

Listados con `?q=&page=&limit=&sort=&dir=&f_<col>=` seguros: las columnas salen de tus listas,
los valores van como parámetros.

```go
func UsersAPI(c *bluebird.Ctx) error {
	q := table.Parse(c.QueryValues(), table.Options{
		Sortable: []string{"name", "email", "created_at"}, Filterable: []string{"role", "active"},
		DefaultSort: "created_at", DefaultDir: "desc", DefaultLimit: 25, MaxLimit: 100,
	})
	res, err := table.Paginate[models.User](c, q, "name", "email") // columnas de búsqueda (OR)
	if err != nil { return err }
	return c.JSON(res) // {data, total, page, limit, totalPages, query}
}

// Con condiciones fijas (multi-tenant):
res, err := table.PaginateQuery(model.Query[Order](c).WhereEq("tenant_id", tid), q, "customer")
```

En plantillas: `{{ .Pagination .res }}`, `href="{{ .res.Query.SortURL "name" }}"`,
`{{ .res.Query.URL "page" "2" }}`. La búsqueda escapa `%` y `_` y no distingue mayúsculas.

Exportación CSV lista para Excel en español (BOM UTF-8 + separador `;` + protección contra formula injection):

```go
csvBytes, err := table.ExportCSV[Order](c, q, []table.Column[Order]{
	table.Col("Fecha", func(o Order) string { return o.CreatedAt.Format("02/01/2006") }),
	table.Col("Total", func(o Order) string { return fmt.Sprintf("%.2f", o.Total) }),
}, "customer")
if err != nil { return err }
return c.AttachmentBytes("ordenes.csv", "text/csv; charset=utf-8", csvBytes)
// También: table.ExportQueryCSV, table.ToCSV, table.WriteCSV (si no pasás columnas usa reflexión)
```

---

## 🔎 SEO

- Cada página: `<title>` con `TITLE_TEMPLATE`, description, keywords, robots, canonical,
  Open Graph, Twitter Card, JSON-LD (escapado contra `</script>`), favicon con cache busting.
- `app.SEO(...)` publica `/sitemap.xml` y `/robots.txt`:

```go
app.SEO(seo.Options{
	Disallow: []string{"/checkout"},            // se suman a /api/, /admin, /dashboard, /login, /register…
	Exclude:  []string{"/gracias"},             // fuera del sitemap automático
	Sitemap: func(ctx context.Context, s *seo.Sitemap) error {
		posts, err := model.Query[Post](ctx).WhereNotNull("published_at").All()
		for _, p := range posts {
			s.Add("/blog/"+p.Slug, seo.LastMod(p.UpdatedAt), seo.ChangeFreq("weekly"), seo.Priority(0.8))
		}
		s.AddLocalized("/precios", []string{"es", "en"}) // /es/precios, /en/precios con hreflang
		return err
	},
})
```

Las rutas GET sin parámetros se agregan solas (salvo privadas y `.NoIndex()`). Los prefijos se
comparan por segmentos enteros (`/admin` no oculta `/administracion`). Con más de 50.000 direcciones,
`/sitemap.xml` pasa a ser un índice de varias páginas. Definí `APP_URL`: sin ella los enlaces salen del
header `Host`. A quien inició sesión las páginas se le envían con `Cache-Control: private, no-cache`. Fuera de
producción `robots.txt` bloquea todo (`ROBOTS_BLOCK_NON_PROD=false` para desactivarlo).

---

## 🌍 Traducciones (i18n)

```json
// resources/lang/es.json  (anidado → "auth.login")
{ "auth": { "login": "Ingresar", "welcome": "Hola, {name}" } }
```

```go
c.T("auth.welcome", "name", u.Name)            // en el idioma de la request
i18n.T("en", "auth.login")                       // explícito
```
```html
{{ .T "auth.welcome" "name" .User.Name }}  ·  <a href="?lang=en">English</a>
```

Idioma: `?lang=xx` (se guarda en cookie) → cookie `lang` → `Accept-Language` → `LANG_DEFAULT`.
Si falta una clave se usa el idioma por defecto y luego la clave misma. `render.Title("clave")`
también traduce. Los mensajes de validación y de error del framework están en es/en/pt/fr.

---

## 🧱 Middlewares

Stack por defecto (desactivable con `bluebird.WithoutDefaults()`): `RequestID` → `Logger` (slog)
→ `Secure` → `Gzip` → `BodyLimit` → `csrf.Middleware` → `auth.Middleware` → `i18n.Middleware`.

| Middleware | Descripción |
| --- | --- |
| `middleware.RequestID` | `X-Request-ID` + `middleware.GetRequestID(ctx)` |
| `middleware.Logger(log)` | Método, ruta, status, duración, bytes, IP, id |
| `middleware.Secure(opts)` | `nosniff`, `X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`, COOP, HSTS (https), CSP opcional |
| `middleware.Gzip` | HTML/CSS/JS/JSON/SVG > 1 KB (respeta WebSocket y SSE) |
| `middleware.BodyLimit(n)` | 413 si el body supera `n` |
| `middleware.CORS(opts)` | Preflight y headers CORS |
| `middleware.Timeout(d)` | Cancela el contexto |
| `middleware.NoCache` · `middleware.BasicAuth(u, p, realm)` · `middleware.Recover(log)` | Varios |

---

## ⏱ Tareas periódicas y hooks

```go
app.Every(time.Hour, "limpiar-sesiones", func(ctx context.Context) error {
	_, err := db.Exec(ctx, "DELETE FROM _bluebird_revoked_sessions WHERE expires_at < ?", time.Now().Unix())
	return err
})
app.OnStart(func(ctx context.Context) error { return precalentarCache(ctx) })
app.OnShutdown(func(ctx context.Context) error { return cola.Flush(ctx) })
app.Command("stock:import", "Importa el stock", func(ctx context.Context, args []string) error { … })
```

El servidor se apaga ordenadamente con `SIGINT`/`SIGTERM` (termina requests en curso, cierra
WebSockets, la base y los hooks). `GET /healthz` responde `{"status":"ok"}` (y verifica la base), sin
revelar la versión.

---

### Cola de jobs

```go
q := jobs.New(db.Default(), jobs.Options{Workers: 4, KeepDone: 7 * 24 * time.Hour})
jobs.RegisterJSON(q, "email.bienvenida", func(ctx context.Context, p Bienvenida) error { … })
q.Start(ctx)
id, err := q.Enqueue(c, "email.bienvenida", Bienvenida{UserID: u.ID}, jobs.WithDelay(time.Minute))
```

Se guarda en la base, con reintentos y espera creciente. Si el proceso muere con un job a medias,
otro worker lo retoma cuando vence su `Lease` (2 min; se renueva mientras el job trabaja), así que
**un job puede ejecutarse más de una vez**: hacelos repetibles. `KeepDone` borra los terminados viejos
(`q.Prune` a mano). Desde la consola: `jobs:list --status failed`, `jobs:retry <id>` y `jobs:prune`.

---

## 💻 CLI

`bluebird help` muestra todo. **`bluebird make model Post` es igual a `bluebird make:model Post`**
(lo mismo para `migrate status`, `make crud`, etc.). Dentro de un proyecto también ejecuta tus
comandos (`bluebird stock:import`), y ante un error de tipeo sugiere el parecido.

### Proyecto

| Comando | Descripción |
| --- | --- |
| `bluebird new <nombre>` | Proyecto completo listo para correr |
| `bluebird dev` | Compila, ejecuta con `APP_DEBUG=true` y reinicia al cambiar `.go`/`.env`; el navegador se recarga solo |
| `bluebird make:model Post [--fields …] [--soft] [--uuid]` | `app/models/post.go` (se registra solo) |
| `bluebird make:crud Product [--fields …] [--api] [--react]` | Modelo + handlers + páginas (DataTable + form) + rutas en `app/routes.go`. Con `--api`, solo JSON. Si el modelo ya existe usa sus campos |
| `bluebird make:handler Contact` | `app/handlers/contact.go` |
| `bluebird make:middleware Audit` | `app/middleware/audit.go` |
| `bluebird make:page about` | `resources/views/pages/about.html` (acepta `blog/post`) |
| `bluebird make:ui [button input …] [--force]` | Copia componentes UI para editarlos |
| `bluebird css build` · `css watch` | Tailwind v4 standalone (sin Node) → `public/css/app.css` |
| `bluebird build [--os linux --arch arm64] [--all] [--desktop] [--installer] [--out dist]` | Binarios `CGO_ENABLED=0 -trimpath -s -w` (compila el CSS antes) |
| `bluebird react:init` · `react:dev` · `react:build` · `react:types` · `react:routes` · `react:ui` | Ver [React](#-react-modo-híbrido) |
| `bluebird deploy:init` · `deploy [--setup]` · `deploy:rollback` | Ver [Despliegue](#-despliegue-en-vps) |

`--fields` arma el modelo, el formulario, la validación y la tabla de una vez:

```bash
bluebird make:crud Product --fields "name:string!,price:float=0,active:bool=true,notes:text?,published_at:date?"
```

Tipos: `string`, `text`, `email`, `url`, `int`, `float`, `bool`, `date`, `datetime`. Después del tipo:
`!` único, `?` opcional (NULL), `=valor` por defecto.

`category:ref` apunta a otro modelo que ya existe en `app/models` (`Category`): crea la columna
`category_id` con su clave foránea, un `<select>` en el formulario y la comprobación de que el registro
existe. Con otro nombre: `author:ref:User?`.

### Comandos del binario de la app

El CLI los ejecuta con `go run .`; en producción se usan directamente: `./miapp <comando>`.

| Comando | Descripción |
| --- | --- |
| `serve [--host --port]` | Servidor HTTP (comando por defecto) |
| `desktop [--addr --no-idle-exit --tray]` | Modo aplicación de escritorio |
| `routes` | Lista de rutas |
| `migrate` · `migrate:status` · `migrate:rollback [--steps N]` · `migrate:fresh [--force] [--seed]` | Migraciones |
| `make:migration [nombre]` · `make:seed <nombre>` | Generadores que necesitan los modelos compilados |
| `seed [--force] [nombres…]` | Seeds |
| `key:generate [--write] [--force]` | `APP_KEY` nueva (la escribe en `.env`; `--force` para reemplazar una existente: cierra las sesiones y deja ilegibles los secretos 2FA) |
| `key:rotate` · `key:reseal [tabla.columna…]` | [Cambiar `APP_KEY`](#cambiar-app_key) sin cerrar sesiones |
| `user:create <email> [--name] [--role admin] [--password-stdin]` | Crea un usuario (sin `--password-stdin` genera la contraseña y la muestra una vez) |
| `user:password <email>` · `2fa:reset <email>` | Cambia la contraseña · apaga el 2FA de quien perdió el teléfono. Cierran sus sesiones |
| `jobs:list [--status failed]` · `jobs:retry <id…>\|--all` · `jobs:prune [--age 168h] [--failed]` | Cola de jobs |
| `db:backup [--gzip] [--keep N]` | Copia consistente de SQLite con `VACUUM INTO` → `storage/backups/` |
| `db:restore <archivo>` | Restaura un `.db` o `.db.gz` |
| `version` · `help` · comandos propios (`app.Command`) | |

---

## 🖥 Aplicación de escritorio

El mismo binario funciona como app de escritorio: levanta el servidor en `127.0.0.1` en un puerto
libre y abre una ventana de **Edge, Chrome, Chromium o Brave en modo app** (sin pestañas ni barra
de direcciones). En Windows Edge siempre está instalado. Si no encuentra ninguno abre el navegador
por defecto.

```bash
./miapp desktop                          # probarlo
bluebird build --desktop --all           # binarios que abren la ventana con doble clic (Windows sin consola)
```

- **Datos en la carpeta del usuario:** `%AppData%\<App>` (Windows), `~/Library/Application Support/<App>`
  (macOS), `~/.config/<App>` (Linux): base SQLite, uploads, logs y una `APP_KEY` propia por
  instalación.
- Las migraciones se aplican solas al arrancar.
- **Una sola instancia:** si ya está abierta, solo abre otra ventana.
- **Logs automáticos a archivo:** `desktop.Prepare` / `Run` redirige los logs del framework a
  `<DataDir>/logs/app.log` (con rotación a `.1` al superar 5 MB), funcionando sin consola incluso
  en builds `-ldflags="-H windowsgui"`.
- **Acceso LAN y modo en segundo plano / System Tray:** configurá `ListenAddr: "0.0.0.0:0"`
  (`DESKTOP_ADDR` o `--addr`), `NoIdleExit: true` (`DESKTOP_NO_IDLE_EXIT`, `DESKTOP_IDLE_EXIT=0`),
  `KeepAlive func() bool` / `desktop.SetKeepAlive(bool)` o `Tray: true` (`DESKTOP_TRAY` o `--tray`)
  para mantener el servidor vivo al cerrar la ventana (por ejemplo para acceso móvil QR + OTP en red
  local). En Windows muestra ícono nativo en la bandeja del sistema (`Abrir` / `Salir`) sin CGO;
  en macOS/Linux mantiene el servidor activo en segundo plano. `desktop.Quit()` cierra desde código.
- **Diálogos nativos sin CGO:** `desktop.PickFolder(desktop.DialogOptions{Title: "Elegir carpeta"})`
  y `desktop.PickFile(desktop.DialogOptions{Filters: ...})` abren el selector nativo de
  Windows/macOS/Linux y devuelven `desktop.ErrCancelled` si el usuario cancela.
- **Auto-login local opcional:** `desktop.AutoAuth(...)` autentica solo loopback (`127.0.0.1`/`::1`)
  en `DESKTOP_MODE` sin exponer acceso automático a clientes LAN ni detrás de proxies.
- El código de acceso LAN admite 5 intentos por dispositivo y 30 en total cada 15 minutos.
- Se cierra sola cuando se cierra la última ventana (`DESKTOP_IDLE_EXIT`, 4 s por defecto) salvo
  que `NoIdleExit`, `KeepAlive` o `Tray` estén activos.
- Cookies sin `Secure` (corre en `http://127.0.0.1`).
- Variables: `DESKTOP_BROWSER`, `DESKTOP_WIDTH`/`DESKTOP_HEIGHT`, `DESKTOP_ADDR`,
  `DESKTOP_IDLE_EXIT`, `DESKTOP_NO_IDLE_EXIT`, `DESKTOP_TRAY`, `DESKTOP_DATA_DIR`.

Todo el sistema (auth, SQLite, uploads, WebSocket) funciona igual que en la web. Con
`bluebird build --installer --version 1.2.0` se arma además el instalador: `.exe` si está `makensis`
(o los scripts de NSIS y WiX), `.dmg` en macOS y `.AppImage` si está `appimagetool`. No firma los
ejecutables: usá las herramientas de cada plataforma.

---

## ⚛ React (modo híbrido)

Go responde las rutas y React dibuja las páginas, sin una API aparte:

```bash
bluebird new tienda --react                 # o react:init dentro de un proyecto
bluebird make:auth --react --force          # login, registro y 2FA en React
bluebird make:crud Product --react --fields "name:string!,price:float"
bluebird react:types && bluebird react:routes   # tipos de tus structs y rutas con nombre
bluebird react:dev                          # Vite + app; en producción: react:build y build
```

```go
app.Get("/products", func(c *bluebird.Ctx) error {
	return c.React("Products/Index", bluebird.M{"items": items}, render.Title("Productos"))
})
```

```tsx
import { Link, useForm, visit, http, usePage } from "@bluebird";

const form = useForm({ name: "", photo: null as File | null });  // con archivos se envía como multipart
form.post("/products").catch(() => {});   // form.errors.name, form.message, form.processing
<Link href="/products/new">Nuevo</Link>   // sin recargar; otros sitios y anclas abren como siempre
```

`c.Redirect` después de un formulario abre esa página en el cliente. Todas las páginas reciben
`auth.user` (id, nombre, email, rol y permisos; nunca `Data` ni el id de sesión), `flashes`, `lang` y
`appName`. Los proyectos creados antes de esta versión actualizan el cliente con
`bluebird react:init --client`.

---

## 🚀 Despliegue en VPS

### Opción 1: asistente (systemd + nginx/Caddy + Certbot)

```bash
bluebird deploy:init        # pregunta dominio, www, SSH, carpeta, usuario, puerto, arquitectura,
                            # proxy (nginx | caddy | none), Certbot, email, UFW
bluebird deploy --setup     # primera vez: prepara el servidor y despliega
bluebird deploy             # cada vez: compila, sube, migra, reinicia y verifica /healthz
bluebird deploy --with-db   # además reemplaza la base del servidor por la local: detiene el servicio,
                            # respalda la actual y la repone si falla la migración o el health check
bluebird deploy:rollback    # vuelve a la versión anterior
```

Genera en `deploy/` (archivos tuyos, revisalos y versionalos salvo `.env.production`):

| Archivo | Contenido |
| --- | --- |
| `<app>.service` | Unidad systemd con `Restart=always`, hardening (`ProtectSystem=strict`, `NoNewPrivileges`, `ReadWritePaths` solo en `shared/`), `TRUSTED_PROXIES=1` |
| `nginx.conf` / `Caddyfile` | Proxy con WebSocket/SSE, `X-Forwarded-*`, límite de body, caché de `/_bb/` |
| `setup.sh` | Usuario de sistema, carpetas, systemd, instala nginx + Certbot (o Caddy), certificado, UFW |
| `deploy.sh` | `bluebird build --os linux`, sube el binario a `releases/<fecha>`, primera vez copia `.env.production`, `migrate`, cambia el symlink `current`, reinicia, health check, conserva 5 releases |
| `rollback.sh` | Apunta `current` a la release anterior |
| `.env.production` | Producción con una `APP_KEY` nueva (no se sube a git) |

Estructura en el servidor:

```
/opt/miapp/
├── current -> releases/20261112190000
├── releases/<fecha>/miapp
└── shared/            # WorkingDirectory: .env, database/app.db, storage/ (sobreviven a los deploys)
```

> No hace falta PM2: systemd reinicia el proceso, guarda los logs (`journalctl -u miapp -f`) y lo
> levanta al arrancar el servidor.

### Opción 2: sin proxy (HTTPS automático en el binario)

```bash
TLS_AUTOCERT=true TLS_DOMAINS=midominio.com,www.midominio.com TLS_EMAIL=yo@midominio.com ./miapp serve
```

Escucha en `:443` con certificados de Let's Encrypt (renovación automática, guardados en
`storage/certs`) y redirige `:80` → https. `deploy:init` con proxy `none` lo configura (con
`CAP_NET_BIND_SERVICE`). También: `TLS_CERT`/`TLS_KEY` para certificados propios.

### Opción 3: a mano

```bash
bluebird build --os linux --arch amd64
scp dist/miapp-linux-amd64 servidor:/opt/miapp/miapp
ssh servidor 'cd /opt/miapp && ./miapp migrate && systemctl restart miapp'
```

Backups: `./miapp db:backup` (puede programarse con `app.Every` o cron). Para replicación
continua de SQLite a S3 se puede sumar [Litestream](https://litestream.io).

---

## 🧪 Tests

`bluebird.NewTestApp(t, ...)` crea una instancia aislada por test con su propio `TempDir` y
SQLite dedicada en `ta.DB` (sin pisar `db.Default()`), ideal para tests HTTP paralelos:

```go
func TestHome(t *testing.T) {
	t.Parallel()
	ta := bluebird.NewTestApp(t) // usa WithDB interno aislado y limpia en t.Cleanup
	ta.Get("/ping", func(c *bluebird.Ctx) error { return c.OK("ok") })

	res := ta.Call(http.MethodGet, "/ping", nil)
	if res.Code != 200 {
		t.Fatal(res.Code)
	}
}
```

- Helpers en `TestApp`: `ta.Call(...)`, `ta.CallJSON(...)`, `ta.Do(req)`, `ta.AttachCSRF(req)`,
  `ta.DoAs(id, req)` (inyecta `auth.Identity` sin cookies) y `ta.Context()` (lleva el `*db.DB`
  del test para `db.*` y `model.*`).
- Para tests que modifican configuración global de entorno o `.env`, usá `config.Reset()`,
  `i18n.Reset()`, `bluebird.WithCleanConfig()` o `bluebird.WithConfig(map[string]string{...})`
  (que restauran el snapshot anterior al finalizar el test). `bluebird.WithoutDB()` omite abrir
  una SQLite temporal.
- `auth.WithIdentity(ctx, &auth.Identity{…})` simula un usuario en tests de funciones. El framework
  tiene tests de integración (render, partials, CSRF, sesiones, revocación, JWT, roles, WebSocket),
  del ORM y migraciones sobre SQLite real, y de cada paquete: `go test -race ./...`.

---

## 🔒 Seguridad por defecto

- Sesiones cifradas y autenticadas (AES-256-GCM), `HttpOnly`, `SameSite=Lax`, `Secure` en https,
  revocables.
- JWT solo HS256, comparación en tiempo constante, `exp`/`nbf`.
- argon2id con parámetros OWASP; rehash automático de hashes viejos.
- CSRF de dos capas (`CrossOriginProtection` + token).
- `html/template` escapa según el contexto (HTML, atributos, JS, URLs); JSON-LD y datos de
  componentes escapados contra `</script>`; claves sensibles nunca se envían a DataTables.
- Anti mass-assignment en `Bind` (`bind:"-"`, también en estructuras anidadas), validación declarativa.
- ORM: identificadores validados, valores siempre parametrizados, sin `UPDATE`/`DELETE` masivos
  accidentales.
- Uploads: MIME real, sin ejecutables, `os.Root`, servidos con `nosniff` + CSP `sandbox`.
- Headers de seguridad, HSTS en https, límite de body, timeouts del servidor (Slowloris).
- Rate limit con IP real que no se puede falsificar (`TRUSTED_PROXIES`), y además por cuenta en login,
  2FA y reset de contraseña.
- Códigos 2FA de un solo uso; restablecer la contraseña cierra todas las sesiones.
- Redirects post-login solo a rutas locales (`bluebird.LocalURL`).
- Webhooks salientes: no llegan a redes internas ni siguen redirecciones.
- WebSocket con verificación de `Origin`, auth y límite de tamaño.
- Quitar el rol o cerrar la sesión también corta los WebSocket y SSE abiertos.
- `APP_KEY` se puede rotar sin cerrar sesiones ni perder los secretos 2FA.
- Las páginas de quien inició sesión no quedan en cachés compartidas.
- `config` en plantillas nunca expone claves, secretos ni contraseñas.

---

## 🔄 Equivalencias con @seip/nextjs y Lila

| @seip/nextjs / Lila | BlueBird |
| --- | --- |
| `db.query(sql, params)` / `{ return_row: true }` | `db.Query(c, sql, args…)` / `db.First(…)` |
| `db.paginate`, `db.transaction` | `db.Default().Paginate`, `db.Tx(c, fn)` |
| `class User extends Model { static schema }` | `type User struct { model.Base; … }` con tags `db`/`validate` |
| `User.create/find/first/update/delete/restore` | `model.Create/Find/First/Update/Delete/Restore` |
| `User.all({ where: { age: { $gte: 18 } } })` | `model.Query[User](c).Where("age >= ?", 18).All()` |
| `oneMany` / `belongsTo` | `model.LoadMany` / `model.LoadOne` |
| `npx seip make:migration` / `migrate` / `seed` | `bluebird make:migration` / `migrate` / `seed` |
| `Auth.login/logout/user/handleProxy` | `c.Login`, `c.Logout`, `c.User`, `auth.Required/Guest/Role` |
| `Hash.make/verify/needsRehash` | `hash.Make/Verify/NeedsRehash` (argon2id; acepta scrypt/bcrypt) |
| `RateLimit.check` | `ratelimit.PerIP`, `ratelimit.New(...).Allow` |
| `new Validator(rules, "es")` | struct tags + `bluebird.Bind[T](c)` |
| `Upload.save` | `c.Upload(field, upload.Options{…})` |
| `TableQuery.parse/paginate` | `table.Parse`, `table.Paginate[T]` |
| `Seo.registerRoute`, sitemap/robots | `app.SEO(seo.Options{Sitemap: …})` |
| `WebSocketManager` (worker PM2) | `ws.NewHub` en el mismo binario + `Bluebird.ws()` |
| `make:ecosystem` + `nginx:conf` | `bluebird deploy:init` (systemd + nginx/Caddy + Certbot) |
| `make:desktop` (Electron) | `./miapp desktop` / `bluebird build --desktop` (sin Electron) |
| `render(request, "page", title=…)` (Lila) | `c.Render("page", data, render.Title(…))` |
| `lila-client.js`, `data-lila-outlet`, `Lila.navigate` | `bluebird.js`, `data-bb-outlet`, `Bluebird.navigate` |
| `lila("toast", …)`, `Http()`, `data-lila-form` | `bb("toast", …)`, `Http()`, `data-bb-form` |
| `{{ datatable(…) }}`, `{{ carousel(…) }}` | `{{ datatable … }}`, `{{ carousel … }}` |
| `make:ui` (componentes React) | `bluebird make:ui` (componentes Go template + Tailwind) |

---

## 🗺 Roadmap

Implementado en esta versión: todo lo documentado arriba. Próximos pasos propuestos:

- Optimización de imágenes (redimensionado/WebP) en uploads.
- Rutas localizadas (`/es/…`, `/en/…`) y helper `hreflang`.
- Métricas (`/_bb/stats`) protegidas y panel de logs.
- Firma de los instaladores de escritorio y `.msi` compilado.

---

## 📄 Licencia

MIT © Andres Paiva. `assets/js/tailwind.js` es `@tailwindcss/browser` 4.3.2 (MIT, Tailwind Labs).
