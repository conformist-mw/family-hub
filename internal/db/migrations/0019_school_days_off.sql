-- Days the school holds no lessons: holidays and breaks. The timetable is
-- read off past weeks and the school publishes no calendar, so nothing but
-- the family can say that a coming day is off; /noschool writes them here.
--
-- One row per day rather than a range per break: overlapping entries merge by
-- themselves and calling off part of a break is a plain delete.

-- +goose Up

CREATE TABLE school_days_off (
    day TEXT NOT NULL PRIMARY KEY                      -- YYYY-MM-DD, local
);

-- +goose Down
DROP TABLE IF EXISTS school_days_off;
