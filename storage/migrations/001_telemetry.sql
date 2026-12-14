-- Apply once to a DeviceWorkbench database with the migration owner.
-- Runtime capabilities, credentials and customer-configured tables are
-- separate migrations; do not run this as an unauthenticated HTTP importer.

CREATE SCHEMA workbench;
REVOKE ALL ON SCHEMA workbench FROM PUBLIC;

CREATE DOMAIN workbench.short_key AS text
    CHECK (VALUE ~ '^[a-z][a-z0-9_]{0,31}$');

CREATE TABLE workbench.site (
    site_id uuid PRIMARY KEY,
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 80)
);

CREATE TABLE workbench.device (
    site_id uuid NOT NULL REFERENCES workbench.site,
    device_id uuid NOT NULL,
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 80),
    PRIMARY KEY (site_id, device_id)
);

CREATE TABLE workbench.profile_revision (
    site_id uuid NOT NULL REFERENCES workbench.site,
    profile_key workbench.short_key NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    definition jsonb NOT NULL CHECK (jsonb_typeof(definition) = 'object'),
    PRIMARY KEY (site_id, profile_key, revision)
);

CREATE TABLE workbench.profile_field (
    site_id uuid NOT NULL,
    profile_key workbench.short_key NOT NULL,
    revision bigint NOT NULL,
    field_key workbench.short_key NOT NULL,
    kind text NOT NULL CHECK (kind IN ('u32', 'i32', 'f32', 'bool')),
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 80),
    unit text NOT NULL DEFAULT '' CHECK (char_length(unit) <= 24),
    CHECK (kind <> 'bool' OR unit = ''),
    PRIMARY KEY (site_id, profile_key, revision, field_key),
    UNIQUE (site_id, profile_key, revision, field_key, kind),
    FOREIGN KEY (site_id, profile_key, revision)
        REFERENCES workbench.profile_revision
);

CREATE TABLE workbench.telemetry_event (
    site_id uuid NOT NULL,
    device_id uuid NOT NULL,
    event_id uuid NOT NULL,
    profile_key workbench.short_key NOT NULL,
    revision bigint NOT NULL,
    received_at timestamptz NOT NULL DEFAULT statement_timestamp() CHECK (isfinite(received_at)),
    PRIMARY KEY (site_id, device_id, event_id),
    UNIQUE (site_id, device_id, event_id, profile_key, revision),
    FOREIGN KEY (site_id, device_id) REFERENCES workbench.device,
    FOREIGN KEY (site_id, profile_key, revision)
        REFERENCES workbench.profile_revision
);
CREATE INDEX telemetry_event_recent ON workbench.telemetry_event
    (site_id, device_id, received_at DESC, event_id DESC);

-- Write only fields present in the event. Never copy a previous reading
-- forward to this table: missing and measured-zero are different facts.
CREATE TABLE workbench.telemetry_value (
    site_id uuid NOT NULL,
    device_id uuid NOT NULL,
    event_id uuid NOT NULL,
    profile_key workbench.short_key NOT NULL,
    revision bigint NOT NULL,
    field_key workbench.short_key NOT NULL,
    kind text NOT NULL,
    numeric_value double precision,
    boolean_value boolean,
    PRIMARY KEY (site_id, device_id, event_id, field_key),
    CHECK (
        (kind = 'bool' AND boolean_value IS NOT NULL AND numeric_value IS NULL)
        OR
        (kind <> 'bool' AND boolean_value IS NULL AND numeric_value IS NOT NULL
            AND numeric_value > '-Infinity'::double precision
            AND numeric_value < 'Infinity'::double precision)
    ),
    FOREIGN KEY (site_id, device_id, event_id, profile_key, revision)
        REFERENCES workbench.telemetry_event
        (site_id, device_id, event_id, profile_key, revision),
    FOREIGN KEY (site_id, profile_key, revision, field_key, kind)
        REFERENCES workbench.profile_field
        (site_id, profile_key, revision, field_key, kind)
);
