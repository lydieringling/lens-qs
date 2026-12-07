-- Existing drawing 10 already covers S2 - SM - L - VID2.
INSERT INTO sample_types(id, seq_no, drawing_no, sample_model, sample_spec, sample_size, sample_side)
VALUES
 ('sample-type-27', '27', 'S1 - MD - R - VID2', 'VID2', 'S1', 'MD', 'R'),
 ('sample-type-28', '28', 'S1 - MD - L - VID2', 'VID2', 'S1', 'MD', 'L'),
 ('sample-type-29', '29', 'S1 - LG - R - VID2', 'VID2', 'S1', 'LG', 'R'),
 ('sample-type-30', '30', 'S1 - LG - L - VID2', 'VID2', 'S1', 'LG', 'L'),
 ('sample-type-31', '31', 'S2 - SM - R - VID2', 'VID2', 'S2', 'SM', 'R'),
 ('sample-type-32', '32', 'S2 - MD - L - VID2', 'VID2', 'S2', 'MD', 'L'),
 ('sample-type-33', '33', 'S2 - MD - R - VID2', 'VID2', 'S2', 'MD', 'R');

-- Invalidate automatic parse caches when the reference directory gains drawings.
UPDATE shared_catalog_state
SET version=version+1
WHERE id=1 AND EXISTS (
 SELECT 1 FROM sample_types s
 WHERE s.seq_no BETWEEN '27' AND '33'
   AND NOT EXISTS (SELECT 1 FROM sample_drawings d WHERE d.drawing_no=s.drawing_no)
);

-- Keep existing auxiliary entries, including metadata and disabled status.
-- A manually assigned sequence takes precedence in the auxiliary directory.
INSERT INTO sample_drawings(id, seq_no, drawing_no, model_code, spec_code, size_code, side_code, created_at, updated_at)
SELECT 'reference-drawing-' || s.seq_no,
 CASE WHEN NOT EXISTS (SELECT 1 FROM sample_drawings d WHERE d.seq_no=s.seq_no) THEN s.seq_no END,
 s.drawing_no, s.sample_model, s.sample_spec, s.sample_size, s.sample_side,
 to_char(CURRENT_TIMESTAMP AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), to_char(CURRENT_TIMESTAMP AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
FROM sample_types s
WHERE s.seq_no BETWEEN '27' AND '33'
  AND NOT EXISTS (SELECT 1 FROM sample_drawings d WHERE d.drawing_no=s.drawing_no);
