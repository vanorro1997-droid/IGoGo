ALTER TABLE trip_segments DROP CONSTRAINT trip_segments_kind_check;
ALTER TABLE trip_segments ADD CONSTRAINT trip_segments_kind_check
    CHECK (kind IN ('walk', 'wait', 'train', 'bus', 'metro', 'tram'));
