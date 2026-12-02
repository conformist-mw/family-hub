-- The lessons the child attended, as the school's CRM records them and its
-- report portal shows them: when each started, the class group, and whether he
-- came, came on time and stayed to the end. The bot announces the first
-- lesson of a day that went wrong and sums the day up in the evening; this
-- table is what tells a lesson it has seen from one that just appeared.
--
-- The portal is the only writer and adds a lesson two to three hours after it
-- ends. A lesson is keyed by its start and group, and stored once: what the
-- first sight said is what was announced. An empty table is seeded silently,
-- as the grades are — what happened before the bot looked is history.

-- +goose Up

CREATE TABLE school_attendance (
    starts_at  TEXT    NOT NULL,                       -- YYYY-MM-DDTHH:MM, local
    grp        TEXT    NOT NULL CHECK (grp <> ''),     -- the CRM's class group
    visited    INTEGER NOT NULL,
    on_time    INTEGER NOT NULL,
    to_end     INTEGER NOT NULL,
    minutes    REAL    NOT NULL,
    seen_at    TEXT    NOT NULL,
    PRIMARY KEY (starts_at, grp)
);

-- +goose Down
DROP TABLE IF EXISTS school_attendance;
