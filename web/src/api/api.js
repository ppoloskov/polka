// API client for the new UI. The base URL comes from a build-time
// environment variable (VITE_API_URL), which lets you run `npm run dev`
// alongside the C++ server without touching the sources.
//
//   .env.local   →   VITE_API_URL=http://192.168.3.31:12791/
//
// In production builds (when the frontend is embedded into qrc and served
// by the server itself) baseUrl stays empty and all requests go to the same origin.

const baseUrl = import.meta.env.VITE_API_URL ?? "";

const buildUrl = (path) => {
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

import { getLang } from "../i18n";

const request = async (path, init = {}) => {
  const res = await fetch(buildUrl(path), {
    credentials: "include",
    headers: { "X-Polka-Lang": getLang(), ...(init.headers ?? {}) },
    ...init,
  });
  if (!res.ok) {
    const err = new Error(`Request failed: ${res.status} ${path}`);
    err.status = res.status;
    throw err;
  }
  return res;
};

export const api = {
  baseUrl,
  buildUrl,

  async getJson(path) {
    const res = await request(path);
    return res.json();
  },

  async getBlob(path) {
    const res = await request(path);
    return res.blob();
  },

  async getText(path) {
    const res = await request(path);
    return res.text();
  },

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
