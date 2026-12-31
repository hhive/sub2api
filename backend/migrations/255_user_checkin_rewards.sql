CREATE TABLE IF NOT EXISTS user_checkin_rewards (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    tier_id BIGINT NOT NULL,
    checkin_date DATE NOT NULL,
    checkin_month DATE GENERATED ALWAYS AS
        (date_trunc('month', checkin_date::timestamp)::date) STORED,
    amount_cents BIGINT NOT NULL CHECK (amount_cents BETWEEN 1 AND 1000000000),
    signed_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > signed_at),
    claimed_at TIMESTAMPTZ,
    UNIQUE (user_id, checkin_date),
    CHECK (checkin_date = (signed_at AT TIME ZONE 'Asia/Shanghai')::date),
    CHECK (claimed_at IS NULL OR (claimed_at >= signed_at AND claimed_at < expires_at))
);

CREATE INDEX IF NOT EXISTS idx_checkin_month ON user_checkin_rewards (user_id, checkin_month);
CREATE INDEX IF NOT EXISTS idx_checkin_pending ON user_checkin_rewards (user_id, expires_at, id)
    WHERE claimed_at IS NULL;
