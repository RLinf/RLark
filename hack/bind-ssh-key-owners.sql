-- Run with psql -X -v tenant_id=... -v owner_id=... -v approved_keys='[...]' -f ...
-- Requires a completed SSH policy migration and fingerprint backfill.
-- approved_keys is the reviewed set of all existing keys in this tenant,
-- each containing the stable ID, legacy alias and OpenSSH SHA256 fingerprint.
\set ON_ERROR_STOP on
BEGIN;
SELECT pg_advisory_xact_lock(72757461726778);
LOCK TABLE ssh_user_keys IN SHARE ROW EXCLUSIVE MODE;
CREATE TEMP TABLE binding_target(tenant_id text NOT NULL, owner_id text NOT NULL,
    CHECK (tenant_id ~ '^(default|te-[0-9a-f]{16})$'),
    CHECK (owner_id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$')) ON COMMIT DROP;
INSERT INTO binding_target VALUES (:'tenant_id', :'owner_id');
CREATE TEMP TABLE approved (
    id text PRIMARY KEY CHECK (id ~ '^[a-zA-Z0-9._-]+-[a-zA-Z0-9._-]+$'),
    alias text NOT NULL CHECK (alias <> ''),
    fingerprint text NOT NULL UNIQUE,
    name text NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 128 AND name = btrim(name))
) ON COMMIT DROP;
INSERT INTO approved
SELECT id, alias, fingerprint, coalesce(name, alias)
FROM jsonb_to_recordset(:'approved_keys'::jsonb) AS entries(id text, alias text, fingerprint text, name text);
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT FROM approved) OR
       EXISTS (
           SELECT FROM (
               SELECT k.record_id AS id, k.manager_config::jsonb->>'alias' AS alias,
                      k.fingerprint AS stored_fingerprint, k.managed_by, k."user" AS login,
                      k.manager_config::jsonb->>'apiVersion' AS api_version,
                      'SHA256:' || rtrim(encode(sha256(decode((regexp_split_to_array(btrim(k.public_key), '[[:space:]]+'))[2], 'base64')), 'base64'), '=') AS fingerprint,
                      k.manager_config::jsonb->>'ownerID' AS owner_id,target.owner_id AS expected_owner
                 FROM ssh_user_keys k JOIN binding_target target USING (tenant_id)
           ) live FULL OUTER JOIN approved planned USING (id)
           WHERE planned.id IS NULL OR live.id IS NULL OR live.alias IS DISTINCT FROM planned.alias
              OR live.fingerprint IS DISTINCT FROM planned.fingerprint OR live.stored_fingerprint IS DISTINCT FROM planned.fingerprint
              OR live.managed_by NOT IN ('legacy-unverified', 'rlark-gateway')
              OR (live.managed_by='legacy-unverified' AND (live.owner_id IS NOT NULL OR live.login IS DISTINCT FROM planned.alias))
              OR (live.managed_by='rlark-gateway' AND (live.owner_id IS DISTINCT FROM live.expected_owner
                  OR live.api_version IS DISTINCT FROM 'gateway.rlark.io/v1alpha1'
                  OR live.login IS DISTINCT FROM 'account:' || live.expected_owner))
       )
    THEN
       RAISE EXCEPTION 'Reviewed keys differ from live tenant catalog; inspect ownership and fingerprints';
    END IF;
END
$migration$;
UPDATE ssh_user_keys k
   SET managed_by='rlark-gateway', manager_ref=approved.name,
       "user"='account:' || target.owner_id,
       manager_config=(k.manager_config::jsonb || jsonb_build_object(
           'apiVersion','gateway.rlark.io/v1alpha1','ownerID',target.owner_id,'name',approved.name,
           'access',jsonb_build_object('login','authorizedKeys','forward','none')))::text,
       access_policy='{}', version=gen_random_uuid()::text, updated_at=clock_timestamp()
  FROM binding_target target, approved
 WHERE k.tenant_id=target.tenant_id AND k.record_id=approved.id AND k.managed_by='legacy-unverified';
COMMIT;
