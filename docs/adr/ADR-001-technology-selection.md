# ADR-001: Technology Selection

- **Status:** Accepted
- **Date:** 2026-12-02
- **Decision Makers:** Project Owner & Architecture Review

## Context

RoomStatusCampus is a backend API providing live campus room availability to display screens built by the JVSI promotion. The project must be delivered in approximately two weeks and satisfy:

- Google Admin SDK Directory API (`resources.buildings`, `resources.calendars`) and Google Calendar API (`events.list`) integration.
- Strict compatibility with the mandatory `/api/v1` REST contract and OpenAPI/Swagger documentation.
- Mandatory two-tier in-memory cache (metadata >= 1h, events 1–5 min) with atomic updates, stale-data resilience during Google outages, and background synchronization.
- Multi-campus support, administrative closures, advanced room search, alternative-room suggestions, historical occupancy analytics, explainable availability prediction, CSV/PDF reports, real-time SSE updates, and asynchronous SSRF-safe webhooks with retries.
- High concurrency safety, race-condition verification, automated testing, and lightweight Docker deployment.

Two primary technology stacks were evaluated: **Go** and **Java 21 with Spring Boot 3**.

## Comparison

| Criterion | Go (1.24+ / `chi` / `pgx`) | Java 21 / Spring Boot 3 |
|---|---|---|
| Google Workspace APIs | Official `google.golang.org/api` + `golang.org/x/oauth2/google`; idiomatic, `context`-aware | Official `google-api-services-*`; mature but verbose builder patterns |
| REST & OpenAPI | `chi` + `net/http`; contract-first `openapi/openapi.yaml` + Swagger UI | Spring Web + `springdoc-openapi` auto-generation from annotations |
| Cache & background sync | `atomic.Pointer` snapshots + `singleflight.Group` + `time.Ticker` | `Caffeine` / `AtomicReference` + `@Scheduled` |
| Concurrency & race safety | Goroutines, channels, `context.Context`, built-in `go test -race` | Virtual threads (Java 21), no built-in dynamic race detector |
| Real-time SSE | Native `http.Flusher` + bounded channels; tiny memory footprint | `SseEmitter`; servlet timeout and disconnect edge cases |
| Webhooks & SSRF safety | Bounded worker pool + custom `net.Dialer.Control` IP validation | `@Async` / `ThreadPoolTaskExecutor` + custom HTTP client |
| Persistence & migrations | PostgreSQL 16 + `pgx/v5` + `goose` (explicit SQL, predictable performance) | Spring Data JPA + Flyway (fast CRUD, ORM indirection) |
| Analytics & CSV/PDF | SQL aggregations + stdlib `encoding/csv` + `go-pdf/fpdf` | SQL/JPA + OpenCSV + OpenPDF/PDFBox |
| Docker footprint | ~15–25 MB multi-stage static binary, <100 ms startup, ~30 MB RAM | ~180–250 MB JRE image, 2–5 s startup, ~200+ MB RAM |
| 2-week delivery & clarity | Fast compile/test loop, zero framework magic, easy to explain in defense | Fast CRUD scaffolding, higher framework indirection for concurrency/shutdown |

## Decision

Select **Go (minimum `go 1.24`)** with the following focused libraries:

- **HTTP router:** `github.com/go-chi/chi/v5` over standard `net/http`
- **Database:** PostgreSQL 16 with `github.com/jackc/pgx/v5` (`pgxpool`) and `goose` SQL migrations
- **Google APIs:** `google.golang.org/api` (`admin/directory/v1`, `calendar/v3`) and `golang.org/x/oauth2/google`
- **Concurrency:** stdlib `sync/atomic`, `context`, and `golang.org/x/sync/singleflight`
- **Observability:** stdlib `log/slog`
- **Reports:** stdlib `encoding/csv` and `github.com/go-pdf/fpdf`
- **API Docs:** Contract-first `openapi/openapi.yaml` served via embedded Swagger UI

## Consequences

### Positive
- Lock-free immutable cache swaps (`atomic.Pointer`) and stampede prevention (`singleflight`) are simple, explicit, and verifiable with `go test -race`.
- Uniform `context.Context` propagation simplifies timeouts, cancellation, SSE cleanup, and graceful shutdown.
- Fast local feedback loop and lightweight Docker containers support the two-week schedule.

### Trade-offs & Mitigations
- **No annotation-based OpenAPI generation:** `openapi/openapi.yaml` is maintained contract-first and verified via automated API contract tests.
- **Explicit SQL and validation:** Slightly more boilerplate than JPA/Bean Validation, compensated by zero ORM surprises and clear, reviewable code.
- **Lower-level PDF layout:** `go-pdf/fpdf` is more manual than JasperReports, which is acceptable for clean tabular occupancy reports.
