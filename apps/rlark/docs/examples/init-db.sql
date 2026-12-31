-- Initialize database for persistencer
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

-- Create rlark database (if not exists)
-- SELECT 'CREATE DATABASE rlark' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'rlark')\gexec

-- Grant permissions
GRANT ALL PRIVILEGES ON DATABASE rlark TO postgres;

-- Disposable Compose database only. Gateway grants access to the scheduling
-- view in the transaction that creates it. No grants on application tables.
CREATE ROLE rlark_node_reader LOGIN PASSWORD 'node-reader-dev-only'
    NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE;
ALTER ROLE rlark_node_reader SET default_transaction_read_only = on;
GRANT CONNECT ON DATABASE rlark TO rlark_node_reader;
GRANT USAGE ON SCHEMA public TO rlark_node_reader;

-- Gateway grants the default-network controller its column privileges after migration.
CREATE ROLE rlark_domain_writer LOGIN PASSWORD 'domain-writer-dev-only'
    NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE;
GRANT CONNECT ON DATABASE rlark TO rlark_domain_writer;
GRANT USAGE ON SCHEMA public TO rlark_domain_writer;
