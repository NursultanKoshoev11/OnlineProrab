-- The free trial belongs to a phone number, not to a users row. Without this
-- ledger an account could be deleted and registered again with the same
-- number for an endless series of 30-day trials. The phone is stored only as
-- a peppered hash, so a deleted account leaves no readable number behind.
CREATE TABLE IF NOT EXISTS trial_grants (
    phone_hash TEXT PRIMARY KEY,
    granted_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
