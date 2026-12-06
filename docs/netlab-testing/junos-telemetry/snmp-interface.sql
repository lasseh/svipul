-- svipul into junos-telemetry: the SNMP side of interface data.
--
-- Test-only. Applied by hand, as postgres, to the lab database that
-- README.rst next to this file sets up. It is not a junos-telemetry
-- migration: that project owns its schema, and this is what such a
-- migration would hold. It copies migration 0007_access's dial-out
-- model: svipul's Skogul SQL sender calls one SECURITY DEFINER function
-- per interface, the login can do nothing but EXECUTE it, and the
-- function runs as an owner role that holds only the grants it needs.
--
-- What gNMI writes for the same interface (lab 16, 2026-12-06), and so
-- what this writes:
--   interface_counters     octets, unicast, multicast, broadcast, errors,
--                          discards. in_pkts, in_fcs_errors and
--                          carrier_transitions stay NULL: IF-MIB has no
--                          counter that means the same. oper_status stays
--                          NULL, as gNMI leaves it.
--   telemetry_generic      /interfaces/interface/state/oper-status
--                          (OpenConfig's UP, DOWN, ...) and .../high-speed
--                          (Mb/s), tagged interface/name, where the API
--                          reads them.
--   interfaces.description ifAlias, as gNMI's description does.
--
-- The time is svipul's poll time, not the device's (D4 in junos-telemetry
-- uses Notification.timestamp): SNMP carries no time per value.
BEGIN;

ALTER TABLE devices DROP CONSTRAINT devices_mode_check;
ALTER TABLE devices ADD CONSTRAINT devices_mode_check CHECK (mode IN ('gnmi', 'skogul', 'snmp'));

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'snmp_ingest') THEN
        CREATE ROLE snmp_ingest NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'snmp_writer') THEN
        CREATE ROLE snmp_writer NOLOGIN;
    END IF;
END
$$;

-- One call per interface. Skogul's SQL sender runs every metric of an
-- order in one transaction and rolls all of it back on an error, so this
-- never raises: bad input is a silent skip, as in the dial-out function.
CREATE FUNCTION snmp_interface(
    ts             TIMESTAMPTZ,
    p_hostname     TEXT,
    p_if_name      TEXT,
    p_alias        TEXT,
    p_high_speed   BIGINT,
    p_oper_status  TEXT,
    p_in_octets    NUMERIC,
    p_out_octets   NUMERIC,
    p_in_uc_pkts   BIGINT,
    p_out_uc_pkts  BIGINT,
    p_in_mc_pkts   BIGINT,
    p_out_mc_pkts  BIGINT,
    p_in_bc_pkts   BIGINT,
    p_out_bc_pkts  BIGINT,
    p_in_errors    BIGINT,
    p_out_errors   BIGINT,
    p_in_discards  BIGINT,
    p_out_discards BIGINT
) RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $fn$
DECLARE
    did  BIGINT;
    iid  BIGINT;
    oper TEXT;
    tags JSONB;
BEGIN
    IF ts IS NULL OR p_hostname IS NULL OR p_if_name IS NULL THEN
        RETURN;
    END IF;
    IF ts < now() - interval '1 hour' OR ts > now() + interval '5 minutes' THEN
        RETURN;
    END IF;
    IF length(p_if_name) > 64 THEN
        RETURN;
    END IF;
    -- The collector's ingest.exclude_interfaces default, as in 0007.
    IF p_if_name ~ '^(bme|jsrv|fxp|em|pp|vme|cbp|pip|pic|ams|esi|mtun|tap|lsi|dsc|me[0-9]|fti|gre|ipip|gr-|pfe|pfh|pim[de]|vtep|vcp)' THEN
        RETURN;
    END IF;

    -- Exact hostname, else one unique FQDN-or-short-name match, and only
    -- a device that inventory marks as polled by SNMP.
    SELECT device_id INTO did FROM devices WHERE hostname = p_hostname AND enabled AND mode = 'snmp';
    IF did IS NULL THEN
        SELECT min(device_id) INTO did
        FROM devices
        WHERE enabled
          AND mode = 'snmp'
          AND (hostname LIKE p_hostname || '.%' OR p_hostname LIKE hostname || '.%')
        HAVING count(*) = 1;
    END IF;
    IF did IS NULL THEN
        RETURN;
    END IF;

    SELECT interface_id INTO iid FROM interfaces WHERE device_id = did AND name = p_if_name;
    IF iid IS NULL THEN
        INSERT INTO interfaces (device_id, name, description)
        VALUES (did, p_if_name, NULLIF(p_alias, ''))
        ON CONFLICT (device_id, name) DO UPDATE SET name = EXCLUDED.name
        RETURNING interface_id INTO iid;
    ELSE
        -- Written only when it changed, so the steady state stays read-only.
        UPDATE interfaces SET description = NULLIF(p_alias, '')
        WHERE interface_id = iid AND description IS DISTINCT FROM NULLIF(p_alias, '');
    END IF;

    INSERT INTO interface_counters (
        time, device_id, interface_id,
        in_octets, out_octets,
        in_unicast_pkts, out_unicast_pkts,
        in_multicast_pkts, out_multicast_pkts,
        in_broadcast_pkts, out_broadcast_pkts,
        in_errors, out_errors,
        in_discards, out_discards
    ) VALUES (
        ts, did, iid,
        p_in_octets, p_out_octets,
        p_in_uc_pkts, p_out_uc_pkts,
        p_in_mc_pkts, p_out_mc_pkts,
        p_in_bc_pkts, p_out_bc_pkts,
        p_in_errors, p_out_errors,
        p_in_discards, p_out_discards
    );

    -- svipul sends ifOperStatus as "up(1)", or 1 for a numeric order.
    -- IF-MIB's seven values have OpenConfig names of the same meaning.
    oper := CASE coalesce(substring(p_oper_status FROM '\((\d+)\)$'), substring(p_oper_status FROM '^(\d+)$'))
        WHEN '1' THEN 'UP'
        WHEN '2' THEN 'DOWN'
        WHEN '3' THEN 'TESTING'
        WHEN '4' THEN 'UNKNOWN'
        WHEN '5' THEN 'DORMANT'
        WHEN '6' THEN 'NOT_PRESENT'
        WHEN '7' THEN 'LOWER_LAYER_DOWN'
    END;
    tags := jsonb_build_object('interface/name', p_if_name, 'sensor', 'snmp');
    IF oper IS NOT NULL THEN
        INSERT INTO telemetry_generic (time, device_id, sensor_path, metric_name, tags, value_str)
        VALUES (ts, did, '/interfaces/interface/state/oper-status', 'oper-status', tags, oper);
    END IF;
    IF p_high_speed IS NOT NULL THEN
        INSERT INTO telemetry_generic (time, device_id, sensor_path, metric_name, tags, value_int)
        VALUES (ts, did, '/interfaces/interface/state/high-speed', 'high-speed', tags, p_high_speed);
    END IF;
END;
$fn$;

ALTER FUNCTION snmp_interface(TIMESTAMPTZ, TEXT, TEXT, TEXT, BIGINT, TEXT, NUMERIC, NUMERIC, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT) OWNER TO snmp_writer;
REVOKE ALL ON FUNCTION snmp_interface(TIMESTAMPTZ, TEXT, TEXT, TEXT, BIGINT, TEXT, NUMERIC, NUMERIC, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION snmp_interface(TIMESTAMPTZ, TEXT, TEXT, TEXT, BIGINT, TEXT, NUMERIC, NUMERIC, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BIGINT) TO snmp_ingest;

GRANT SELECT ON devices TO snmp_writer;
GRANT SELECT, INSERT, UPDATE ON interfaces TO snmp_writer;
GRANT INSERT ON interface_counters, telemetry_generic TO snmp_writer;

-- Lab devices. sw1 is polled by SNMP only. r1-snmp and r2-snmp are r1 and
-- r2 again, polled by SNMP into rows of their own, to hold up against the
-- same routers' gNMI rows. In production inventory sets the mode.
INSERT INTO devices (hostname, mgmt_address, platform, junos_version, site, labels, mode) VALUES
    ('sw1',     '192.168.16.103', 'vJunos-switch', '26.2R1.7',    'lab', '{"site": "lab"}', 'snmp'),
    ('r1-snmp', '192.168.16.101', 'vJunos-router', '26.2R1.7',    'lab', '{"site": "lab"}', 'snmp'),
    ('r2-snmp', '192.168.16.102', 'vJunos-router', '23.4R2-S2.1', 'lab', '{"site": "lab"}', 'snmp')
ON CONFLICT (hostname) DO UPDATE SET mode = EXCLUDED.mode;

COMMIT;
