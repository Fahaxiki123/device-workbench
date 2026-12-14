-- Isolated, synthetic integration test. Leaves no inserted rows.
BEGIN;
INSERT INTO workbench.site VALUES
 ('00000000-0000-4000-8000-000000000001','Site A'),
 ('00000000-0000-4000-8000-000000000002','Site B');
INSERT INTO workbench.device VALUES
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','A test terminal'),
 ('00000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000101','B test terminal');
INSERT INTO workbench.profile_revision VALUES
 ('00000000-0000-4000-8000-000000000001','fixture',1,'{}'),
 ('00000000-0000-4000-8000-000000000002','fixture',1,'{}');
INSERT INTO workbench.profile_field VALUES
 ('00000000-0000-4000-8000-000000000001','fixture',1,'temperature','f32','Temperature','C'),
 ('00000000-0000-4000-8000-000000000001','fixture',1,'motor','bool','Motor',''),
 ('00000000-0000-4000-8000-000000000002','fixture',1,'temperature','f32','Temperature','C');
-- The device sees 20, two status-only frames, then 30. A separate site has 99.
INSERT INTO workbench.telemetry_event VALUES
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000201','fixture',1,'2025-01-01T00:00:01Z'),
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000202','fixture',1,'2025-01-01T00:00:02Z'),
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000203','fixture',1,'2025-01-01T00:00:03Z'),
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000204','fixture',1,'2025-01-01T00:00:04Z'),
 ('00000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000201','fixture',1,'2025-01-01T00:00:01Z');
INSERT INTO workbench.telemetry_value VALUES
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000201','fixture',1,'temperature','f32',20,NULL),
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000202','fixture',1,'motor','bool',NULL,true),
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000203','fixture',1,'motor','bool',NULL,false),
 ('00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000204','fixture',1,'temperature','f32',30,NULL),
 ('00000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000201','fixture',1,'temperature','f32',99,NULL);

DO $$
DECLARE samples bigint; mean_value double precision;
BEGIN
    SELECT count(*), avg(v.numeric_value) INTO samples, mean_value
      FROM workbench.telemetry_value v
      JOIN workbench.telemetry_event e USING (site_id,device_id,event_id)
     WHERE v.site_id='00000000-0000-4000-8000-000000000001'
       AND v.device_id='00000000-0000-4000-8000-000000000101'
       AND v.field_key='temperature'
       AND e.received_at BETWEEN '2025-01-01T00:00:00Z' AND '2025-01-01T00:00:05Z';
    IF samples <> 2 OR mean_value IS DISTINCT FROM 25 THEN
        RAISE EXCEPTION 'status or other-site values polluted temperature average';
    END IF;
    BEGIN
        INSERT INTO workbench.telemetry_value VALUES
         ('00000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000101','00000000-0000-4000-8000-000000000204','fixture',1,'temperature','f32',30,NULL);
        RAISE EXCEPTION 'accepted cross-site event';
    EXCEPTION WHEN foreign_key_violation THEN NULL;
    END;
    BEGIN
        UPDATE workbench.telemetry_value SET revision=2 WHERE field_key='temperature';
        RAISE EXCEPTION 'accepted inconsistent profile revision';
    EXCEPTION WHEN foreign_key_violation THEN NULL;
    END;
    BEGIN
        UPDATE workbench.telemetry_value SET numeric_value='NaN' WHERE field_key='temperature';
        RAISE EXCEPTION 'accepted nonfinite data';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        UPDATE workbench.telemetry_value SET kind='i32' WHERE field_key='temperature';
        RAISE EXCEPTION 'accepted wrong field kind';
    EXCEPTION WHEN foreign_key_violation THEN NULL;
    END;
    BEGIN
        INSERT INTO workbench.telemetry_event SELECT * FROM workbench.telemetry_event LIMIT 1;
        RAISE EXCEPTION 'accepted duplicate event identity';
    EXCEPTION WHEN unique_violation THEN NULL;
    END;
END $$;

ROLLBACK;
