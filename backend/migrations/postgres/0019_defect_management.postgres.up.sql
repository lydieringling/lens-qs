ALTER TABLE revision_lines ALTER COLUMN seq TYPE BIGINT;

CREATE TABLE defect_items (
 code TEXT PRIMARY KEY,
 label TEXT NOT NULL,
 sort_no BIGINT NOT NULL,
 active INTEGER NOT NULL CHECK(active IN (0,1)),
 legacy INTEGER NOT NULL CHECK(legacy IN (0,1) AND (legacy=0 OR active=0)),
 version BIGINT NOT NULL CHECK(version>0)
);
CREATE UNIQUE INDEX uq_custom_defect_label ON defect_items(label) WHERE legacy=0;

CREATE TABLE operation_defect_configs (
 operation_id TEXT PRIMARY KEY REFERENCES dict_items(id),
 version BIGINT NOT NULL CHECK(version>1)
);
CREATE TABLE operation_defect_items (
 operation_id TEXT NOT NULL REFERENCES operation_defect_configs(operation_id) ON DELETE CASCADE,
 defect_code TEXT NOT NULL REFERENCES defect_items(code) ON DELETE CASCADE,
 PRIMARY KEY(operation_id,defect_code)
);
CREATE INDEX idx_operation_defect_code ON operation_defect_items(defect_code,operation_id);

CREATE TABLE revision_defect_items (
 revision_id TEXT NOT NULL REFERENCES submission_revisions(id) ON DELETE CASCADE,
 defect_code TEXT NOT NULL REFERENCES defect_items(code),
 label TEXT NOT NULL,
 PRIMARY KEY(revision_id,defect_code)
);
CREATE INDEX idx_revision_defect_code ON revision_defect_items(defect_code,revision_id);

CREATE TABLE revision_line_defects (
 revision_id TEXT NOT NULL,
 seq BIGINT NOT NULL,
 defect_code TEXT NOT NULL,
 concave BIGINT CHECK(concave>=0),
 convex BIGINT CHECK(convex>=0),
 both_faces BIGINT CHECK(both_faces>=0),
 CHECK(concave IS NOT NULL OR convex IS NOT NULL OR both_faces IS NOT NULL),
 PRIMARY KEY(revision_id,seq,defect_code),
 FOREIGN KEY(revision_id,seq) REFERENCES revision_lines(revision_id,seq) ON DELETE CASCADE,
 FOREIGN KEY(revision_id,defect_code) REFERENCES revision_defect_items(revision_id,defect_code) ON DELETE CASCADE
);
