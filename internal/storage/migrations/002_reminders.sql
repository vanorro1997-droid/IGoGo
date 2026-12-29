CREATE TABLE reminders (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    trip_id         bigint NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    kind            text NOT NULL CHECK (kind IN ('prepare', 'leave')),
    due_at          timestamptz NOT NULL,
    status          text NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'processing', 'sent', 'cancelled', 'failed', 'expired')),
    attempts        integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL,
    dedupe_key      uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    lease_token     uuid,
    locked_until    timestamptz,
    UNIQUE (trip_id, kind),
    CHECK ((status = 'processing') = (lease_token IS NOT NULL)),
    CHECK ((status = 'processing') = (locked_until IS NOT NULL))
);

CREATE INDEX reminders_queue_idx ON reminders(next_attempt_at, id)
    WHERE status IN ('pending', 'processing');
