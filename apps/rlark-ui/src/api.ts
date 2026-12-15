import { logger, Field } from "./logger.js";

export const AUTH_TOKEN_KEY = "rlark-auth-token";
export const AUTH_ROLE_KEY = "rlark-auth-role";
export const UNAUTHORIZED_EVENT = "rlark:unauthorized";
export const LANGUAGE_KEY = "rlark-language";

export type AuthRole = "admin" | "user";

export interface LoginResponse {
  ok: boolean;
  role: AuthRole;
  token: string;
  expiresAt: string;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    public body?: unknown,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export function storeAuthSession(token: string, role: AuthRole) {
  sessionStorage.setItem(AUTH_TOKEN_KEY, token);
  sessionStorage.setItem(AUTH_ROLE_KEY, role);
}

export function clearAuthSession() {
  sessionStorage.removeItem(AUTH_TOKEN_KEY);
  sessionStorage.removeItem(AUTH_ROLE_KEY);
  sessionStorage.removeItem("rlark-user-auth");
  sessionStorage.removeItem("rlark-user-name");
  sessionStorage.removeItem("rlark-admin-auth");
  sessionStorage.removeItem("rlark-admin-user-name");
}

export function hasAuthSession(role?: AuthRole) {
  const token = sessionStorage.getItem(AUTH_TOKEN_KEY);
  const storedRole = sessionStorage.getItem(AUTH_ROLE_KEY);
  return Boolean(token && (!role || storedRole === role));
}

// The Gateway renders human-readable messages in the caller's language, so
// every request advertises the console's active UI language. The stored value is
// the same one the language switcher writes.
function currentLanguage(): "zh" | "en" {
  try {
    const raw = localStorage.getItem(LANGUAGE_KEY);
    return raw && (JSON.parse(raw) as string) === "en" ? "en" : "zh";
  } catch {
    return "zh";
  }
}

async function authenticatedFetch(
  input: RequestInfo | URL,
  init: RequestInit = {},
) {
  const headers = new Headers(init.headers);
  const token = sessionStorage.getItem(AUTH_TOKEN_KEY);
  if (token && !headers.has("Authorization")) {
    headers.set("Authorization", `Bearer ${token}`);
  }
  if (!headers.has("Accept-Language")) {
    headers.set("Accept-Language", currentLanguage());
  }

  // Normalize request → {method, path} for structured log fields.
  const url =
    typeof input === "string"
      ? input
      : input instanceof URL
        ? input.toString()
        : input.url;
  const method = init.method ?? "GET";
  const pathForLog = url.includes("?") ? url.slice(0, url.indexOf("?")) : url;

  const start = performance.now();
  let response: Response;
  try {
    response = await fetch(input, { ...init, headers });
  } catch (err) {
    // Network-level failure — log before rethrowing so callers can add more
    // context without duplicating the request-line information.
    const durationS = (performance.now() - start) / 1000;
    logger.error("HTTP request failed", {
      [Field.Method]: method,
      [Field.Path]: pathForLog,
      [Field.DurationS]: Number(durationS.toFixed(3)),
      [Field.Error]: err instanceof Error ? err.message : String(err),
    });
    throw err;
  }

  const durationS = (performance.now() - start) / 1000;

  if (response.status === 401) {
    // Auth failures are always interesting — session just got wiped.
    logger.warn("HTTP request → 401 unauthorized", {
      [Field.Method]: method,
      [Field.Path]: pathForLog,
      [Field.Status]: response.status,
      [Field.DurationS]: Number(durationS.toFixed(3)),
    });
    clearAuthSession();
    window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
  } else if (response.status >= 500) {
    logger.error("HTTP request", {
      [Field.Method]: method,
      [Field.Path]: pathForLog,
      [Field.Status]: response.status,
      [Field.DurationS]: Number(durationS.toFixed(3)),
    });
  } else {
    // 2xx / 3xx / 4xx (other than 401) — info level by default.
    logger.info("HTTP request", {
      [Field.Method]: method,
      [Field.Path]: pathForLog,
      [Field.Status]: response.status,
      [Field.DurationS]: Number(durationS.toFixed(3)),
    });
  }

  return response;
}

// Reads the human-readable detail out of an error body. The Gateway returns
// `message` in its canonical error response; `error` is the legacy form that
// some handlers still emit.
export function errorMessage(body: unknown): string {
  if (!body || typeof body !== "object") return "";
  const record = body as Record<string, unknown>;
  if (typeof record.message === "string") return record.message;
  if (typeof record.error === "string") return record.error;
  return "";
}

async function responseError(response: Response) {
  const text = await response.text();
  let body: unknown = text;
  try {
    body = text ? JSON.parse(text) : undefined;
  } catch {
    // Keep non-JSON error bodies as text.
  }
  // The status stays on ApiError.status for callers that branch on it, but the
  // message shows only the server-provided detail: surfacing "HTTP 409" next to
  // an already localized sentence reads as implementation noise.
  const detail = errorMessage(body) || text;
  return new ApiError(response.status, detail || response.statusText, body);
}

export async function request(
  input: RequestInfo | URL,
  init: Omit<RequestInit, "body"> & { body?: BodyInit | object | null } = {},
) {
  const headers = new Headers(init.headers);
  let body = init.body;
  if (
    body != null &&
    typeof body === "object" &&
    !(body instanceof Blob) &&
    !(body instanceof FormData) &&
    !(body instanceof URLSearchParams) &&
    !(body instanceof ArrayBuffer) &&
    !ArrayBuffer.isView(body)
  ) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(body);
  }
  const response = await authenticatedFetch(input, {
    ...init,
    headers,
    body: body as BodyInit | null | undefined,
  });
  if (!response.ok) throw await responseError(response);
  return response;
}

export async function requestJson<T>(
  input: RequestInfo | URL,
  init: Omit<RequestInit, "body"> & { body?: BodyInit | object | null } = {},
) {
  const response = await request(input, init);
  return (await response.json()) as T;
}

export function withQuery(
  path: string,
  values: Record<string, string | number | boolean | undefined>,
) {
  const query = new URLSearchParams();
  Object.entries(values).forEach(([key, value]) => {
    if (value !== undefined && value !== "") query.set(key, String(value));
  });
  const suffix = query.toString();
  return suffix ? `${path}?${suffix}` : path;
}
