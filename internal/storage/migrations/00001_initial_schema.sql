-- +goose Up
-- +goose StatementBegin

CREATE TABLE campuses (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    slug        TEXT        NOT NULL UNIQUE,
    name        TEXT        NOT NULL,
    timezone    TEXT        NOT NULL DEFAULT 'Europe/Paris',
    is_default  BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Enforce at most one default campus across the entire database.
CREATE UNIQUE INDEX ux_campuses_single_default
    ON campuses (is_default)
    WHERE is_default = TRUE;

CREATE TABLE google_workspace_configs (
    id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    campus_id             UUID        NOT NULL UNIQUE REFERENCES campuses(id) ON DELETE CASCADE,
    provider_mode         TEXT        NOT NULL DEFAULT 'fake'
        CHECK (provider_mode IN ('fake', 'hybrid', 'google')),
    customer_id           TEXT        NOT NULL DEFAULT 'my_customer',
    domain                TEXT        NOT NULL DEFAULT '',
    delegated_admin_email TEXT        NOT NULL DEFAULT '',
    credentials_ref       TEXT        NOT NULL DEFAULT '',
    metadata_ttl_sec      INTEGER     NOT NULL DEFAULT 3600
        CHECK (metadata_ttl_sec >= 3600),
    events_ttl_sec        INTEGER     NOT NULL DEFAULT 120
        CHECK (events_ttl_sec BETWEEN 60 AND 300),
    enabled               BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE metadata_overrides (
    id                     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    campus_id              UUID        NOT NULL REFERENCES campuses(id) ON DELETE CASCADE,
    entity_type            TEXT        NOT NULL CHECK (entity_type IN ('building', 'room')),
    external_key           TEXT        NOT NULL,
    code_override          TEXT,
    name_override          TEXT,
    address_override       TEXT,
    floors_override        TEXT[],
    building_code_override TEXT,
    floor_override         TEXT,
    type_override          TEXT,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (campus_id, entity_type, external_key)
);

CREATE INDEX ix_metadata_overrides_campus
    ON metadata_overrides (campus_id);

CREATE TABLE closures (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    campus_id   UUID        NOT NULL REFERENCES campuses(id) ON DELETE CASCADE,
    scope_type  TEXT        NOT NULL CHECK (scope_type IN ('room', 'building')),
    target_code TEXT        NOT NULL,
    starts_at   TIMESTAMPTZ NOT NULL,
    ends_at     TIMESTAMPTZ NOT NULL,
    reason      TEXT        NOT NULL DEFAULT '',
    created_by  TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (ends_at > starts_at)
);

CREATE INDEX ix_closures_campus_window
    ON closures (campus_id, starts_at, ends_at);

CREATE INDEX ix_closures_campus_target
    ON closures (campus_id, scope_type, target_code);

CREATE TABLE occupancy_observations (
    id            BIGSERIAL   PRIMARY KEY,
    campus_id     UUID        NOT NULL REFERENCES campuses(id) ON DELETE CASCADE,
    room_code     TEXT        NOT NULL,
    building_code TEXT        NOT NULL,
    observed_at   TIMESTAMPTZ NOT NULL,
    day_of_week   SMALLINT    NOT NULL CHECK (day_of_week BETWEEN 0 AND 6),
    slot_hour     SMALLINT    NOT NULL CHECK (slot_hour BETWEEN 0 AND 23),
    status        TEXT        NOT NULL CHECK (status IN ('available', 'occupied', 'upcoming', 'maintenance')),
    UNIQUE (campus_id, room_code, observed_at)
);

CREATE INDEX ix_occupancy_observations_campus_time
    ON occupancy_observations (campus_id, observed_at);

CREATE INDEX ix_occupancy_observations_campus_pattern
    ON occupancy_observations (campus_id, room_code, day_of_week, slot_hour);

CREATE TABLE webhook_subscriptions (
    id                 UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    campus_id          UUID        NOT NULL REFERENCES campuses(id) ON DELETE CASCADE,
    url                TEXT        NOT NULL,
    events             TEXT[]      NOT NULL,
    signing_secret_ref TEXT        NOT NULL DEFAULT '',
    active             BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX ix_webhook_subscriptions_campus_active
    ON webhook_subscriptions (campus_id, active);

CREATE TABLE webhook_deliveries (
    id               UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    subscription_id  UUID        NOT NULL REFERENCES webhook_subscriptions(id) ON DELETE CASCADE,
    event_id         UUID        NOT NULL,
    event_type       TEXT        NOT NULL,
    payload          JSONB       NOT NULL,
    status           TEXT        NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'delivered', 'failed', 'dead')),
    attempts         INTEGER     NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_http_status INTEGER,
    last_error       TEXT        NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    delivered_at     TIMESTAMPTZ,
    UNIQUE (subscription_id, event_id)
);

CREATE INDEX ix_webhook_deliveries_pending
    ON webhook_deliveries (status, next_attempt_at)
    WHERE status IN ('pending', 'failed');

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

DROP TABLE IF EXISTS webhook_deliveries;
DROP TABLE IF EXISTS webhook_subscriptions;
DROP TABLE IF EXISTS occupancy_observations;
DROP TABLE IF EXISTS closures;
DROP TABLE IF EXISTS metadata_overrides;
DROP TABLE IF EXISTS google_workspace_configs;
DROP TABLE IF EXISTS campuses;

-- +goose StatementEnd
