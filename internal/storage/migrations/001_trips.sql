CREATE TABLE trip_plans (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
    timezone text NOT NULL,
    options jsonb NOT NULL CHECK (jsonb_typeof(options) = 'array' AND jsonb_array_length(options) > 0),
    expires_at timestamptz NOT NULL DEFAULT (now() + interval '15 minutes')
);
CREATE INDEX trip_plans_expiry ON trip_plans(expires_at);
CREATE INDEX trip_plans_owner ON trip_plans(user_id);

-- A saved itinerary survives expiry and removal of its temporary plan.
CREATE TABLE trips (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
    plan_id bigint NOT NULL,
    option_id text NOT NULL,
    timezone text NOT NULL,
    leave_at timestamptz NOT NULL,
    arrival_at timestamptz NOT NULL CHECK (arrival_at > leave_at),
    wait_sec integer NOT NULL CHECK (wait_sec >= 0),
    weather jsonb,
    warnings jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, plan_id, option_id)
);

CREATE TABLE trip_segments (
    trip_id bigint NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    seq smallint NOT NULL CHECK (seq > 0),
    kind text NOT NULL CHECK (kind IN ('walk','train','bus')),
    departure_at timestamptz NOT NULL,
    arrival_at timestamptz NOT NULL CHECK (arrival_at >= departure_at),
    details jsonb NOT NULL,
    PRIMARY KEY (trip_id, seq)
);
