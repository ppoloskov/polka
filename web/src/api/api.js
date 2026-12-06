// API client for the UI. The base URL comes from a build-time
// environment variable (VITE_API_URL), which lets you run `npm run dev`
// alongside the server without touching the sources.
//
//   .env.local   →   VITE_API_URL=http://192.168.3.31:12791/
//
// In production builds baseUrl stays empty and all requests go to the same origin.

import { getLang } from "../i18n";

const baseUrl = import.meta.env.VITE_API_URL ?? "";

export const buildUrl = (path) => {
  if (!path) return baseUrl || "/";
  if (/^https?:/i.test(path)) return path;
  if (baseUrl.endsWith("/") && path.startsWith("/")) return baseUrl + path.slice(1);
  if (!baseUrl.endsWith("/") && !path.startsWith("/")) return `${baseUrl}/${path}`;
  return baseUrl + path;
};

const coverVersion = (value) => {
  let hash = 2166136261;
  for (let i = 0; i < value.length; i++) hash = Math.imul(hash ^ value.charCodeAt(i), 16777619);
  return (hash >>> 0).toString(36);
};

let onUnauthorized = null;

export const setUnauthorizedHandler = (fn) => {
  onUnauthorized = typeof fn === "function" ? fn : null;
};

const isAuthCheckPath = (path) => {
  const raw = String(path ?? "").split(/[?#]/)[0];
  let pathname = raw;
  if (/^https?:/i.test(raw)) {
    try {
      pathname = new URL(raw).pathname;
    } catch {
      pathname = raw;
    }
  }
  const clean = pathname.replace(/^\/+/, "");
  return clean === "auth/login" || clean === "auth/me";
};

export const apiFetch = async (
  path,
  { method = "GET", json, body, signal, headers, raw = false } = {}
) => {
  const mergedHeaders = {
    "X-Polka-Lang": getLang(),
    ...(json !== undefined ? { "Content-Type": "application/json" } : {}),
    ...(headers ?? {}),
  };

  const res = await fetch(buildUrl(path), {
    method,
    credentials: "include",
    headers: mergedHeaders,
    body: json !== undefined ? JSON.stringify(json) : body,
    signal,
  });

  if (res.status === 401 && !isAuthCheckPath(path)) {
    onUnauthorized?.();
  }

  if (!res.ok) {
    const text = typeof res.text === "function" ? await res.text().catch(() => "") : "";
    const err = new Error(text.trim() || `Request failed: ${res.status} ${path}`);
    err.status = res.status;
    throw err;
  }

  if (raw) return res;
  if (res.status === 204 || res.headers?.get?.("content-length") === "0") return null;
  return res.json();
};

export const getJson = (path, { signal, headers } = {}) =>
  apiFetch(path, { method: "GET", signal, headers });

export const postJson = (path, json, { signal, headers } = {}) =>
  apiFetch(path, { method: "POST", json, signal, headers });

export const deleteJson = (path, { signal, headers } = {}) =>
  apiFetch(path, { method: "DELETE", signal, headers });

export const getText = async (path, { signal, headers } = {}) => {
  const res = await apiFetch(path, { method: "GET", signal, headers, raw: true });
  return res.text();
};

export const getBlob = async (path, { signal, headers } = {}) => {
  const res = await apiFetch(path, { method: "GET", signal, headers, raw: true });
  return res.blob();
};

export const api = {
  baseUrl,
  buildUrl,
  apiFetch,
  setUnauthorizedHandler,
  getJson,
  postJson,
  deleteJson,
  getBlob,
  getText,

  coverUrl(bookId, version = "") {
    const suffix = version ? `?v=${coverVersion(version)}` : "";
    return buildUrl(`Images/covers/${bookId}${suffix}`);
  },

  fb2Url(bookId) {
    return buildUrl(`Images/fb2/${bookId}`);
  },

  zipUrl(bookId) {
    return buildUrl(`Images/zip/${bookId}`);
  },

  fb2CompactUrl(bookId) {
    return buildUrl(`Images/fb2compact/${bookId}`);
  },
};

export default api;
