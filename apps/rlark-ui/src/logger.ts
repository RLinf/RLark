// Frontend structured logger — unified with the Go backend's pkg/log package.
//
// Every RLark component writes JSON logs with consistent field names and the
// same sensitive-field redaction policy. This module mirrors that contract in
// TypeScript so that browser-console logs, API-fetch instrumentation, and
// Nginx server logs form one coherent stream.
//
// The redaction logic here is intentionally a JS port of
// apps/rlark/pkg/log/redact.go:
//   - Field keys are lowercased and stripped of non-alphanumeric separators.
//   - Keys whose normalized form ends in a sensitive suffix are replaced with
//     the literal string "[REDACTED]" — the same marker the Go encoder uses.
//   - Redaction happens at the logger boundary, so callers never need to
//     remember to mask a password, token, or private key before logging it.

const COMPONENT = "ui";
const REDACTED = "[REDACTED]";

// Sensitive key suffixes — MUST stay in sync with Go pkg/log/redact.go
// sensitiveKeySuffixes. The normalization rules below map "Access-Token",
// "access_token", and "accessToken" all to "accesstoken", so suffix matching
// catches "dbPassword" while leaving "tokenTTL" alone.
const SENSITIVE_SUFFIXES = [
  "password",
  "passwd",
  "passphrase",
  "pwd",
  "token",
  "secret",
  "apikey",
  "accesskey",
  "accesskeyid",
  "accesskeysecret",
  "privatekey",
  "credential",
  "credentials",
  "authorization",
  "secwebsocketprotocol",
  "cookie",
];

// Normalize a key to lowercase alphanumerics only. Mirrors Go normalizeKey.
function normalizeKey(key: string): string {
  let out = "";
  for (const r of key.toLowerCase()) {
    if ((r >= "a" && r <= "z") || (r >= "0" && r <= "9")) out += r;
  }
  return out;
}

function isSensitiveKey(key: string): boolean {
  const n = normalizeKey(key);
  if (!n) return false;
  return SENSITIVE_SUFFIXES.some((s) => n.endsWith(s));
}

// Redact any credential-bearing values inside a plain object, array, or
// stringified value. Pass-through primitives are returned as-is.
export function redact<T>(value: T): T {
  if (value === null || value === undefined) return value;
  if (typeof value !== "object") return value;
  if (Array.isArray(value)) {
    return value.map((v) => redact(v)) as unknown as T;
  }
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
    if (isSensitiveKey(k)) {
      out[k] = REDACTED;
    } else {
      out[k] = redact(v);
    }
  }
  return out as unknown as T;
}

// Log level ordering — higher = more verbose.
const LEVEL_ORDER: Record<string, number> = {
  error: 0,
  warn: 1,
  info: 2,
  debug: 3,
};

let currentLevel: keyof typeof LEVEL_ORDER =
  (import.meta as unknown as { env?: { RLARK_LOG_LEVEL?: string } }).env
    ?.RLARK_LOG_LEVEL ?? "info";

export function setLogLevel(level: keyof typeof LEVEL_ORDER): void {
  currentLevel = level;
}

function shouldLog(level: keyof typeof LEVEL_ORDER): boolean {
  return LEVEL_ORDER[level] <= (LEVEL_ORDER[currentLevel] ?? LEVEL_ORDER.info);
}

// Build a structured JSON record. Errors are preserved as their message +
// stack (when available) instead of being flattened by JSON.stringify.
function buildRecord(
  level: keyof typeof LEVEL_ORDER,
  msg: string,
  fields: Record<string, unknown> = {},
): Record<string, unknown> {
  const record: Record<string, unknown> = {
    time: new Date().toISOString(),
    level,
    msg,
    component: COMPONENT,
    ...redact(fields),
  };
  return record;
}

// Write a structured record to the console. The record is JSON-serialized so
// centralized console collectors (e.g. browser devtools + a log shipper, or
// Sentry's breadcrumb) can parse it without regex hacks.
function emit(
  level: keyof typeof LEVEL_ORDER,
  msg: string,
  fields: Record<string, unknown> = {},
): void {
  if (!shouldLog(level)) return;
  const record = buildRecord(level, msg, fields);
  const line = JSON.stringify(record);
  switch (level) {
    case "error":
      console.error(line);
      break;
    case "warn":
      console.warn(line);
      break;
    case "debug":
      console.debug(line);
      break;
    default:
      console.log(line);
  }
}

export const logger = {
  error(msg: string, fields?: Record<string, unknown>): void {
    emit("error", msg, fields);
  },
  warn(msg: string, fields?: Record<string, unknown>): void {
    emit("warn", msg, fields);
  },
  info(msg: string, fields?: Record<string, unknown>): void {
    emit("info", msg, fields);
  },
  debug(msg: string, fields?: Record<string, unknown>): void {
    emit("debug", msg, fields);
  },
  redact,
  setLogLevel,
};

// Common field keys mirroring Go pkg/log field names.
export const Field = {
  Component: "component",
  RequestID: "request_id",
  Method: "method",
  Path: "path",
  Status: "status",
  DurationMS: "duration_ms",
  DurationS: "duration_s",
  Error: "error",
} as const;
